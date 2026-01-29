package jsonrpc

// Standard JSON-RPC 2.0 error codes.
const (
	// ParseError indicates invalid JSON was received.
	ParseError = -32700

	// InvalidRequest indicates the JSON sent is not a valid Request object.
	InvalidRequest = -32600

	// MethodNotFound indicates the method does not exist / is not available.
	MethodNotFound = -32601

	// InvalidParams indicates invalid method parameter(s).
	InvalidParams = -32602

	// InternalError indicates an internal JSON-RPC error.
	InternalError = -32603
)

// ACP-specific error codes.
const (
	// AuthRequired indicates authentication is required.
	AuthRequired = -32000

	// ResourceNotFound indicates a requested resource was not found.
	ResourceNotFound = -32002
)

// NewParseError creates a parse error response.
func NewParseError(data any) *Response {
	return NewError(nil, ParseError, "Parse error", data)
}

// NewInvalidRequestError creates an invalid request error response.
func NewInvalidRequestError(id *RequestID, data any) *Response {
	return NewError(id, InvalidRequest, "Invalid Request", data)
}

// NewMethodNotFoundError creates a method not found error response.
func NewMethodNotFoundError(id *RequestID, method string) *Response {
	return NewError(id, MethodNotFound, "Method not found: "+method, nil)
}

// NewInvalidParamsError creates an invalid params error response.
func NewInvalidParamsError(id *RequestID, data any) *Response {
	return NewError(id, InvalidParams, "Invalid params", data)
}

// NewInternalError creates an internal error response.
func NewInternalError(id *RequestID, data any) *Response {
	return NewError(id, InternalError, "Internal error", data)
}
