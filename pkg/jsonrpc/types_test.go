package jsonrpc

import (
	"encoding/json"
	"testing"
)

func TestRequestID_String(t *testing.T) {
	tests := []struct {
		name string
		id   RequestID
		want string
	}{
		{"string id", NewStringID("abc"), "abc"},
		{"number id", NewNumberID(42), "42"},
		{"nil id", RequestID{}, "<nil>"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.id.String(); got != tt.want {
				t.Errorf("RequestID.String() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRequestID_MarshalJSON(t *testing.T) {
	tests := []struct {
		name string
		id   RequestID
		want string
	}{
		{"string id", NewStringID("abc"), `"abc"`},
		{"number id", NewNumberID(42), `42`},
		{"nil id", RequestID{}, `null`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.id)
			if err != nil {
				t.Errorf("RequestID.MarshalJSON() error = %v", err)
				return
			}
			if string(got) != tt.want {
				t.Errorf("RequestID.MarshalJSON() = %v, want %v", string(got), tt.want)
			}
		})
	}
}

func TestRequestID_UnmarshalJSON(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantNil bool
	}{
		{"string id", `"abc"`, "abc", false},
		{"number id", `42`, "42", false},
		{"null", `null`, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var id RequestID
			err := json.Unmarshal([]byte(tt.input), &id)
			if err != nil {
				t.Errorf("RequestID.UnmarshalJSON() error = %v", err)
				return
			}
			if tt.wantNil {
				if !id.IsNil() {
					t.Errorf("RequestID.UnmarshalJSON() expected nil, got %v", id.String())
				}
			} else {
				if id.String() != tt.want {
					t.Errorf("RequestID.UnmarshalJSON() = %v, want %v", id.String(), tt.want)
				}
			}
		})
	}
}

func TestRequest_IsNotification(t *testing.T) {
	tests := []struct {
		name string
		req  Request
		want bool
	}{
		{"with id", Request{ID: func() *RequestID { id := NewNumberID(1); return &id }()}, false},
		{"nil id", Request{ID: nil}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.req.IsNotification(); got != tt.want {
				t.Errorf("Request.IsNotification() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewResult(t *testing.T) {
	id := NewNumberID(1)
	resp, err := NewResult(id, map[string]string{"key": "value"})
	if err != nil {
		t.Fatalf("NewResult() error = %v", err)
	}

	if resp.JSONRPC != Version {
		t.Errorf("NewResult().JSONRPC = %v, want %v", resp.JSONRPC, Version)
	}
	if resp.ID == nil || resp.ID.String() != "1" {
		t.Errorf("NewResult().ID = %v, want 1", resp.ID)
	}
	if resp.Error != nil {
		t.Errorf("NewResult().Error = %v, want nil", resp.Error)
	}

	var result map[string]string
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("Unmarshal result error = %v", err)
	}
	if result["key"] != "value" {
		t.Errorf("NewResult().Result = %v, want {key: value}", result)
	}
}

func TestNewError(t *testing.T) {
	id := NewNumberID(1)
	resp := NewError(&id, InvalidParams, "bad params", nil)

	if resp.JSONRPC != Version {
		t.Errorf("NewError().JSONRPC = %v, want %v", resp.JSONRPC, Version)
	}
	if resp.Error == nil {
		t.Fatal("NewError().Error = nil, want error")
	}
	if resp.Error.Code != InvalidParams {
		t.Errorf("NewError().Error.Code = %v, want %v", resp.Error.Code, InvalidParams)
	}
	if resp.Error.Message != "bad params" {
		t.Errorf("NewError().Error.Message = %v, want 'bad params'", resp.Error.Message)
	}
}

func TestMessage_IsRequest(t *testing.T) {
	msg := Message{Method: "test"}
	if !msg.IsRequest() {
		t.Error("Message with Method should be a request")
	}

	msg2 := Message{Result: []byte(`{}`)}
	if msg2.IsRequest() {
		t.Error("Message with Result should not be a request")
	}
}

func TestMessage_IsResponse(t *testing.T) {
	msg := Message{Result: []byte(`{}`)}
	if !msg.IsResponse() {
		t.Error("Message with Result should be a response")
	}

	msg2 := Message{Error: &Error{Code: 1, Message: "error"}}
	if !msg2.IsResponse() {
		t.Error("Message with Error should be a response")
	}

	msg3 := Message{Method: "test"}
	if msg3.IsResponse() {
		t.Error("Message with only Method should not be a response")
	}
}
