package agent

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/echo404/ledger-agent/internal/llm"
)

const maxToolDescriptionRunes = 1024

var toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// RegisteredTool 是注册表中不可变的工具快照。
type RegisteredTool struct {
	tool       Tool
	definition llm.ToolDefinition
	schema     *CompiledSchema
	mode       AccessMode
}

// Definition 返回模型工具定义的深拷贝。
func (t RegisteredTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        t.definition.Name,
		Description: t.definition.Description,
		Parameters:  t.schema.Raw(),
	}
}

// Schema 返回已编译的参数校验器。
func (t RegisteredTool) Schema() *CompiledSchema {
	return t.schema
}

// Tool 返回原始工具实现。
func (t RegisteredTool) Tool() Tool {
	return t.tool
}

// AccessMode 返回工具注册时确定的访问模式。
func (t RegisteredTool) AccessMode() AccessMode {
	return t.mode
}

// Registry 是并发安全的工具注册表。
type Registry struct {
	mu    sync.RWMutex
	tools map[string]RegisteredTool
}

// NewRegistry 创建空工具注册表。
func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]RegisteredTool)}
}

// Register 校验并注册工具，名称、描述、访问模式和参数 Schema 会被冻结为快照。
func (r *Registry) Register(tool Tool) error {
	if isNilTool(tool) {
		return fmt.Errorf("%w：工具不能为空", ErrInvalidTool)
	}
	name := tool.Name()
	if !toolNamePattern.MatchString(name) {
		return fmt.Errorf("%w：%q 必须由 1 到 64 位字母、数字、下划线或连字符组成", ErrInvalidToolName, name)
	}
	description := strings.TrimSpace(tool.Description())
	if utf8.RuneCountInString(description) > maxToolDescriptionRunes {
		return fmt.Errorf("%w：工具 %q 的描述不能超过 %d 个字符", ErrInvalidTool, name, maxToolDescriptionRunes)
	}
	mode := tool.AccessMode()
	if !mode.Valid() {
		return fmt.Errorf("%w：工具 %q 的访问模式 %q 无效", ErrInvalidTool, name, mode)
	}
	schema, err := CompileSchema(tool.Parameters())
	if err != nil {
		return fmt.Errorf("工具 %q 注册失败：%w", name, err)
	}
	registered := RegisteredTool{
		tool: tool,
		definition: llm.ToolDefinition{
			Name:        name,
			Description: description,
			Parameters:  schema.Raw(),
		},
		schema: schema,
		mode:   mode,
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = make(map[string]RegisteredTool)
	}
	if _, exists := r.tools[name]; exists {
		return fmt.Errorf("%w：%q", ErrDuplicateTool, name)
	}
	r.tools[name] = registered
	return nil
}

// Definitions 按工具名升序返回模型工具定义的深拷贝。
func (r *Registry) Definitions() []llm.ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := r.sortedNamesLocked()
	definitions := make([]llm.ToolDefinition, len(names))
	for index, name := range names {
		definitions[index] = r.tools[name].Definition()
	}
	return definitions
}

// Lookup 按名称查询工具快照。
func (r *Registry) Lookup(name string) (RegisteredTool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	tool, exists := r.tools[name]
	return tool, exists
}

// Names 按升序返回已注册工具名称。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.sortedNamesLocked()
}

// Len 返回已注册工具数量。
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.tools)
}

func (r *Registry) sortedNamesLocked() []string {
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func isNilTool(tool Tool) bool {
	if tool == nil {
		return true
	}
	value := reflect.ValueOf(tool)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}
