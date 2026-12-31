package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxSchemaBytes = 64 * 1024
	maxSchemaDepth = 8
)

// CompiledSchema 是已经校验、规范化并可供运行时反复使用的工具参数 Schema。
type CompiledSchema struct {
	raw  json.RawMessage
	root *schemaNode
}

type valueType string

const (
	typeObject  valueType = "object"
	typeString  valueType = "string"
	typeInteger valueType = "integer"
	typeNumber  valueType = "number"
	typeBoolean valueType = "boolean"
	typeArray   valueType = "array"
)

type schemaNode struct {
	typ        valueType
	properties map[string]*schemaNode
	required   map[string]struct{}
	enum       []any
	items      *schemaNode
	minLength  *int
	maxLength  *int
	pattern    *regexp.Regexp
	minimum    *big.Rat
	maximum    *big.Rat
	minItems   *int
	maxItems   *int
}

// CompileSchema 校验受控子集的 JSON Schema，并生成可复用的参数校验器。
// 根节点必须是 object，且所有 object 必须显式声明 additionalProperties: false。
func CompileSchema(raw json.RawMessage) (*CompiledSchema, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, schemaError("不能为空")
	}
	if len(trimmed) > maxSchemaBytes {
		return nil, schemaError("长度不能超过 %d 字节", maxSchemaBytes)
	}
	if !json.Valid(trimmed) {
		return nil, schemaError("不是合法 JSON")
	}
	fields, err := decodeRawObject(trimmed)
	if err != nil {
		return nil, schemaError("根结构必须是 JSON 对象")
	}
	root, err := compileSchemaNode(fields, "$", 0)
	if err != nil {
		return nil, err
	}
	if root.typ != typeObject {
		return nil, schemaError("根节点 type 必须为 object")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return nil, schemaError("压缩失败：%v", err)
	}
	return &CompiledSchema{
		raw:  append(json.RawMessage(nil), compact.Bytes()...),
		root: root,
	}, nil
}

// Raw 返回规范化 Schema 的深拷贝，可安全放入模型工具定义。
func (s *CompiledSchema) Raw() json.RawMessage {
	if s == nil {
		return nil
	}
	return append(json.RawMessage(nil), s.raw...)
}

// Validate 使用编译后的 Schema 校验模型生成的工具参数。
func (s *CompiledSchema) Validate(arguments json.RawMessage) error {
	if s == nil || s.root == nil {
		return fmt.Errorf("%w：Schema 尚未编译", ErrInvalidSchema)
	}
	trimmed := bytes.TrimSpace(arguments)
	if len(trimmed) == 0 {
		return argumentError("$", "参数不能为空")
	}
	value, err := decodeJSONValue(trimmed)
	if err != nil {
		return argumentError("$", "不是合法 JSON：%v", err)
	}
	return validateValue(value, s.root, "$", true)
}

func compileSchemaNode(fields map[string]json.RawMessage, path string, depth int) (*schemaNode, error) {
	if depth > maxSchemaDepth {
		return nil, schemaError("%s 嵌套层级超过 %d", path, maxSchemaDepth)
	}
	rawType, exists := fields["type"]
	if !exists {
		return nil, schemaError("%s 缺少 type", path)
	}
	var typeText string
	if err := json.Unmarshal(rawType, &typeText); err != nil {
		return nil, schemaError("%s 的 type 必须为字符串", path)
	}
	node := &schemaNode{typ: valueType(typeText)}
	switch node.typ {
	case typeObject:
		node.properties = make(map[string]*schemaNode)
		node.required = make(map[string]struct{})
	case typeString, typeInteger, typeNumber, typeBoolean, typeArray:
	default:
		return nil, schemaError("%s 使用了不支持的 type %q", path, typeText)
	}

	allowed := map[string]struct{}{
		"type": {}, "description": {}, "enum": {},
	}
	switch node.typ {
	case typeObject:
		allowed["properties"] = struct{}{}
		allowed["required"] = struct{}{}
		allowed["additionalProperties"] = struct{}{}
	case typeString:
		allowed["minLength"] = struct{}{}
		allowed["maxLength"] = struct{}{}
		allowed["pattern"] = struct{}{}
	case typeInteger, typeNumber:
		allowed["minimum"] = struct{}{}
		allowed["maximum"] = struct{}{}
	case typeArray:
		allowed["items"] = struct{}{}
		allowed["minItems"] = struct{}{}
		allowed["maxItems"] = struct{}{}
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, ok := allowed[key]; !ok {
			return nil, schemaError("%s 使用了不支持的关键字 %q", path, key)
		}
	}
	if rawDescription, ok := fields["description"]; ok {
		var description string
		if err := json.Unmarshal(rawDescription, &description); err != nil {
			return nil, schemaError("%s/description 必须为字符串", path)
		}
	}

	switch node.typ {
	case typeObject:
		if err := compileObjectNode(node, fields, path, depth); err != nil {
			return nil, err
		}
	case typeString:
		if err := compileStringNode(node, fields, path); err != nil {
			return nil, err
		}
	case typeInteger, typeNumber:
		if err := compileNumberNode(node, fields, path); err != nil {
			return nil, err
		}
	case typeArray:
		if err := compileArrayNode(node, fields, path, depth); err != nil {
			return nil, err
		}
	}
	if rawEnum, ok := fields["enum"]; ok {
		values, err := decodeEnum(rawEnum, path)
		if err != nil {
			return nil, err
		}
		for index, value := range values {
			if err := validateValue(value, node, fmt.Sprintf("%s/enum/%d", path, index), false); err != nil {
				return nil, schemaError("%s enum 第 %d 项与类型或约束不匹配：%v", path, index+1, err)
			}
		}
		node.enum = values
	}
	return node, nil
}

func compileObjectNode(node *schemaNode, fields map[string]json.RawMessage, path string, depth int) error {
	rawAdditional, exists := fields["additionalProperties"]
	if !exists {
		return schemaError("%s 必须显式声明 additionalProperties: false", path)
	}
	var additional bool
	if err := json.Unmarshal(rawAdditional, &additional); err != nil {
		return schemaError("%s/additionalProperties 必须为布尔值", path)
	}
	if additional {
		return schemaError("%s/additionalProperties 当前只支持 false", path)
	}
	if rawProperties, ok := fields["properties"]; ok {
		properties, err := decodeRawObject(rawProperties)
		if err != nil {
			return schemaError("%s/properties 必须为对象", path)
		}
		for name, rawSchema := range properties {
			if name == "" {
				return schemaError("%s/properties 不允许空属性名", path)
			}
			propertyFields, err := decodeRawObject(rawSchema)
			if err != nil {
				return schemaError("%s/properties/%s 必须为 Schema 对象", path, escapePointer(name))
			}
			child, err := compileSchemaNode(propertyFields, path+"/properties/"+escapePointer(name), depth+1)
			if err != nil {
				return err
			}
			node.properties[name] = child
		}
	}
	if rawRequired, ok := fields["required"]; ok {
		trimmed := bytes.TrimSpace(rawRequired)
		if len(trimmed) == 0 || trimmed[0] != '[' {
			return schemaError("%s/required 必须为字符串数组", path)
		}
		var required []string
		if err := json.Unmarshal(trimmed, &required); err != nil {
			return schemaError("%s/required 必须为字符串数组", path)
		}
		for _, name := range required {
			if _, ok := node.properties[name]; !ok {
				return schemaError("%s/required 引用了未在 properties 中声明的字段 %q", path, name)
			}
			if _, duplicate := node.required[name]; duplicate {
				return schemaError("%s/required 中字段 %q 重复", path, name)
			}
			node.required[name] = struct{}{}
		}
	}
	return nil
}

func compileStringNode(node *schemaNode, fields map[string]json.RawMessage, path string) error {
	var err error
	if node.minLength, err = parseOptionalNonNegativeInt(fields, "minLength", path); err != nil {
		return err
	}
	if node.maxLength, err = parseOptionalNonNegativeInt(fields, "maxLength", path); err != nil {
		return err
	}
	if node.minLength != nil && node.maxLength != nil && *node.minLength > *node.maxLength {
		return schemaError("%s 的 minLength 不能大于 maxLength", path)
	}
	if rawPattern, ok := fields["pattern"]; ok {
		var pattern string
		if err := json.Unmarshal(rawPattern, &pattern); err != nil {
			return schemaError("%s/pattern 必须为字符串", path)
		}
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return schemaError("%s/pattern 不是合法正则表达式：%v", path, err)
		}
		node.pattern = compiled
	}
	return nil
}

func compileNumberNode(node *schemaNode, fields map[string]json.RawMessage, path string) error {
	var err error
	if node.minimum, err = parseOptionalNumber(fields, "minimum", path); err != nil {
		return err
	}
	if node.maximum, err = parseOptionalNumber(fields, "maximum", path); err != nil {
		return err
	}
	if node.minimum != nil && node.maximum != nil && node.minimum.Cmp(node.maximum) > 0 {
		return schemaError("%s 的 minimum 不能大于 maximum", path)
	}
	return nil
}

func compileArrayNode(node *schemaNode, fields map[string]json.RawMessage, path string, depth int) error {
	rawItems, exists := fields["items"]
	if !exists {
		return schemaError("%s 数组必须声明 items", path)
	}
	itemFields, err := decodeRawObject(rawItems)
	if err != nil {
		return schemaError("%s/items 必须为 Schema 对象", path)
	}
	node.items, err = compileSchemaNode(itemFields, path+"/items", depth+1)
	if err != nil {
		return err
	}
	if node.minItems, err = parseOptionalNonNegativeInt(fields, "minItems", path); err != nil {
		return err
	}
	if node.maxItems, err = parseOptionalNonNegativeInt(fields, "maxItems", path); err != nil {
		return err
	}
	if node.minItems != nil && node.maxItems != nil && *node.minItems > *node.maxItems {
		return schemaError("%s 的 minItems 不能大于 maxItems", path)
	}
	return nil
}

func decodeEnum(raw json.RawMessage, path string) ([]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, schemaError("%s/enum 必须为非空数组", path)
	}
	var rawValues []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawValues); err != nil || len(rawValues) == 0 {
		return nil, schemaError("%s/enum 必须为非空数组", path)
	}
	values := make([]any, len(rawValues))
	for index, rawValue := range rawValues {
		value, err := decodeJSONValue(rawValue)
		if err != nil {
			return nil, schemaError("%s/enum/%d 不是合法 JSON 值", path, index)
		}
		values[index] = value
	}
	return values, nil
}

func validateValue(value any, node *schemaNode, path string, checkEnum bool) error {
	switch node.typ {
	case typeObject:
		object, ok := value.(map[string]any)
		if !ok {
			return argumentError(path, "必须为对象")
		}
		requiredNames := make([]string, 0, len(node.required))
		for name := range node.required {
			requiredNames = append(requiredNames, name)
		}
		sort.Strings(requiredNames)
		for _, name := range requiredNames {
			if _, exists := object[name]; !exists {
				return argumentError(joinPath(path, name), "缺少必填字段")
			}
		}
		keys := make([]string, 0, len(object))
		for name := range object {
			keys = append(keys, name)
		}
		sort.Strings(keys)
		for _, name := range keys {
			child, exists := node.properties[name]
			if !exists {
				return argumentError(joinPath(path, name), "不允许的额外字段")
			}
			if err := validateValue(object[name], child, joinPath(path, name), true); err != nil {
				return err
			}
		}
	case typeString:
		text, ok := value.(string)
		if !ok {
			return argumentError(path, "必须为字符串")
		}
		length := utf8.RuneCountInString(text)
		if node.minLength != nil && length < *node.minLength {
			return argumentError(path, "长度不能小于 %d", *node.minLength)
		}
		if node.maxLength != nil && length > *node.maxLength {
			return argumentError(path, "长度不能大于 %d", *node.maxLength)
		}
		if node.pattern != nil && !node.pattern.MatchString(text) {
			return argumentError(path, "格式不符合 pattern 约束")
		}
	case typeInteger, typeNumber:
		number, ok := value.(json.Number)
		if !ok {
			if node.typ == typeInteger {
				return argumentError(path, "必须为整数")
			}
			return argumentError(path, "必须为数字")
		}
		rational, err := parseJSONNumberRat(number)
		if err != nil {
			return argumentError(path, "不是合法数字")
		}
		if node.typ == typeInteger && !rational.IsInt() {
			return argumentError(path, "必须为整数")
		}
		if node.minimum != nil && rational.Cmp(node.minimum) < 0 {
			return argumentError(path, "不能小于最小值 %s", node.minimum.RatString())
		}
		if node.maximum != nil && rational.Cmp(node.maximum) > 0 {
			return argumentError(path, "不能大于最大值 %s", node.maximum.RatString())
		}
	case typeBoolean:
		if _, ok := value.(bool); !ok {
			return argumentError(path, "必须为布尔值")
		}
	case typeArray:
		array, ok := value.([]any)
		if !ok {
			return argumentError(path, "必须为数组")
		}
		if node.minItems != nil && len(array) < *node.minItems {
			return argumentError(path, "元素数量不能小于 %d", *node.minItems)
		}
		if node.maxItems != nil && len(array) > *node.maxItems {
			return argumentError(path, "元素数量不能大于 %d", *node.maxItems)
		}
		for index, item := range array {
			if err := validateValue(item, node.items, path+"/"+strconv.Itoa(index), true); err != nil {
				return err
			}
		}
	}
	if checkEnum && len(node.enum) > 0 {
		matched := false
		for _, allowed := range node.enum {
			if jsonValuesEqual(value, allowed) {
				matched = true
				break
			}
		}
		if !matched {
			return argumentError(path, "必须为允许的枚举值之一")
		}
	}
	return nil
}

func jsonValuesEqual(left, right any) bool {
	leftNumber, leftIsNumber := left.(json.Number)
	rightNumber, rightIsNumber := right.(json.Number)
	if leftIsNumber || rightIsNumber {
		if !leftIsNumber || !rightIsNumber {
			return false
		}
		leftRat, leftErr := parseJSONNumberRat(leftNumber)
		rightRat, rightErr := parseJSONNumberRat(rightNumber)
		return leftErr == nil && rightErr == nil && leftRat.Cmp(rightRat) == 0
	}
	switch leftValue := left.(type) {
	case string:
		rightValue, ok := right.(string)
		return ok && leftValue == rightValue
	case bool:
		rightValue, ok := right.(bool)
		return ok && leftValue == rightValue
	case nil:
		return right == nil
	case []any:
		rightValue, ok := right.([]any)
		if !ok || len(leftValue) != len(rightValue) {
			return false
		}
		for index := range leftValue {
			if !jsonValuesEqual(leftValue[index], rightValue[index]) {
				return false
			}
		}
		return true
	case map[string]any:
		rightValue, ok := right.(map[string]any)
		if !ok || len(leftValue) != len(rightValue) {
			return false
		}
		for key, item := range leftValue {
			other, exists := rightValue[key]
			if !exists || !jsonValuesEqual(item, other) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func decodeJSONValue(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("存在多余 JSON 内容")
		}
		return nil, err
	}
	return value, nil
}

func decodeRawObject(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("不是对象")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		fields = make(map[string]json.RawMessage)
	}
	return fields, nil
}

func parseOptionalNonNegativeInt(fields map[string]json.RawMessage, key, path string) (*int, error) {
	raw, exists := fields[key]
	if !exists {
		return nil, nil
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil || value < 0 {
		return nil, schemaError("%s/%s 必须为非负整数", path, key)
	}
	return &value, nil
}

func parseOptionalNumber(fields map[string]json.RawMessage, key, path string) (*big.Rat, error) {
	raw, exists := fields[key]
	if !exists {
		return nil, nil
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return nil, schemaError("%s/%s 必须为数字", path, key)
	}
	rational, err := parseJSONNumberRat(number)
	if err != nil {
		return nil, schemaError("%s/%s 必须为数字", path, key)
	}
	return rational, nil
}

func parseJSONNumberRat(number json.Number) (*big.Rat, error) {
	rational, ok := new(big.Rat).SetString(number.String())
	if !ok {
		return nil, fmt.Errorf("无法解析数字 %q", number.String())
	}
	return rational, nil
}

func joinPath(base, segment string) string {
	escaped := strings.NewReplacer("~", "~0", "/", "~1").Replace(segment)
	if base == "" || base == "$" {
		return "/" + escaped
	}
	return base + "/" + escaped
}

func escapePointer(value string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(value)
}

func schemaError(format string, args ...any) error {
	return fmt.Errorf("%w：%s", ErrInvalidSchema, fmt.Sprintf(format, args...))
}

func argumentError(path, format string, args ...any) error {
	return &ArgumentError{Path: path, Message: fmt.Sprintf(format, args...)}
}
