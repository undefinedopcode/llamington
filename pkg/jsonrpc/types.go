// Package jsonrpc provides JSON-RPC 2.0 types and utilities.
package jsonrpc

import (
	"encoding/json"
	"fmt"
	"strings"
)

const Version = "2.0"

// RequestID can be either a string or a number per JSON-RPC 2.0 spec.
type RequestID struct {
	str *string
	num *int64
}

// NewStringID creates a RequestID from a string.
func NewStringID(s string) RequestID {
	return RequestID{str: &s}
}

// NewNumberID creates a RequestID from a number.
func NewNumberID(n int64) RequestID {
	return RequestID{num: &n}
}

// IsNil returns true if the ID is not set.
func (id RequestID) IsNil() bool {
	return id.str == nil && id.num == nil
}

// String returns a string representation of the ID.
func (id RequestID) String() string {
	if id.str != nil {
		return *id.str
	}
	if id.num != nil {
		return fmt.Sprintf("%d", *id.num)
	}
	return "<nil>"
}

// MarshalJSON implements json.Marshaler.
func (id RequestID) MarshalJSON() ([]byte, error) {
	if id.str != nil {
		return json.Marshal(*id.str)
	}
	if id.num != nil {
		return json.Marshal(*id.num)
	}
	return []byte("null"), nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (id *RequestID) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}

	// Try string first
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		id.str = &s
		return nil
	}

	// Try number
	var n int64
	if err := json.Unmarshal(data, &n); err == nil {
		id.num = &n
		return nil
	}

	return fmt.Errorf("invalid request ID: %s", string(data))
}

// Request represents a JSON-RPC 2.0 request.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *RequestID      `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// IsNotification returns true if this is a notification (no ID).
func (r *Request) IsNotification() bool {
	return r.ID == nil || r.ID.IsNil()
}

// Response represents a JSON-RPC 2.0 response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *RequestID      `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// NewResult creates a successful response.
func NewResult(id RequestID, result any) (*Response, error) {
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return &Response{
		JSONRPC: Version,
		ID:      &id,
		Result:  data,
	}, nil
}

// UnmarshalResult unmarshals the result into the provided value.
func (r *Response) UnmarshalResult(v any) error {
	if r.Error != nil {
		return r.Error
	}
	return json.Unmarshal(r.Result, v)
}

// NewError creates an error response.
func NewError(id *RequestID, code int, message string, data any) *Response {
	resp := &Response{
		JSONRPC: Version,
		ID:      id,
		Error: &Error{
			Code:    code,
			Message: message,
		},
	}
	if data != nil {
		if d, err := json.Marshal(data); err == nil {
			resp.Error.Data = d
		}
	}
	return resp
}

// Error represents a JSON-RPC 2.0 error.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
//
// When Data is present it is appended (quoted) so the actual failure detail —
// which the transport places in Data for Internal errors (e.g. a provider HTTP
// error wrapped by handleSessionPrompt) — is not lost when the error is
// stringified by an upper layer (such as the MCP session registry, which puts
// outcome.err.Error() into the structured prompt result).
func (e *Error) Error() string {
	if len(e.Data) > 0 {
		return fmt.Sprintf("jsonrpc error %d: %s: %s", e.Code, e.Message, strings.TrimSpace(string(e.Data)))
	}
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

// Message is a union type that can hold either a Request or Response.
// Used for reading from the transport where we don't know the type ahead of time.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *RequestID      `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// IsRequest returns true if this message is a request or notification.
func (m *Message) IsRequest() bool {
	return m.Method != ""
}

// IsResponse returns true if this message is a response.
func (m *Message) IsResponse() bool {
	return m.Result != nil || m.Error != nil
}

// AsRequest converts the message to a Request.
func (m *Message) AsRequest() *Request {
	return &Request{
		JSONRPC: m.JSONRPC,
		ID:      m.ID,
		Method:  m.Method,
		Params:  m.Params,
	}
}

// AsResponse converts the message to a Response.
func (m *Message) AsResponse() *Response {
	return &Response{
		JSONRPC: m.JSONRPC,
		ID:      m.ID,
		Result:  m.Result,
		Error:   m.Error,
	}
}
