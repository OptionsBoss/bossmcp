package mcp

import (
	"encoding/json"
	"fmt"
)

// ErrorCode is the stable, machine-readable half of a tool error. The AI
// on the other end branches on Code, never on Message (which is free
// text for a human reading the transcript). Later phases add
// consent_denied, consent_timeout and paused (PROMPT.md §5.3, D7) here,
// the same way.
type ErrorCode string

const (
	CodeNotFound        ErrorCode = "not_found"
	CodeInvalidArgument ErrorCode = "invalid_argument"
)

// Error is what every BOSSMCP tool returns on failure. Its Error() is
// JSON because the SDK puts a typed handler's error text verbatim into
// the CallToolResult's content (with IsError set), and JSON is what lets
// the client recover Code from it.
type Error struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func (e *Error) Error() string {
	b, _ := json.Marshal(e)
	return string(b)
}

func notFound(format string, args ...any) *Error {
	return &Error{Code: CodeNotFound, Message: fmt.Sprintf(format, args...)}
}

func invalidArgument(format string, args ...any) *Error {
	return &Error{Code: CodeInvalidArgument, Message: fmt.Sprintf(format, args...)}
}
