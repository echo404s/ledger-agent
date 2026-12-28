package domain

import "errors"

var (
	ErrUnauthenticated    = errors.New("authentication required")
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUsernameTaken      = errors.New("username already exists")
)

// User is the authenticated account exposed to API clients.
type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// NamedOption is a payment method or category available to the current user.
type NamedOption struct {
	ID      string `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Kind    string `json:"kind,omitempty"`
	Default bool   `json:"default,omitempty"`
}

// LedgerMetadata supplies the choices required by the manual entry page.
type LedgerMetadata struct {
	User           User          `json:"user"`
	ConversationID string        `json:"conversation_id"`
	PaymentMethods []NamedOption `json:"payment_methods"`
	Categories     []NamedOption `json:"categories"`
}
