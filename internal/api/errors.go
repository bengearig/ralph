package api

import (
	"encoding/json"
	"net/http"
)

const (
	codeInvalid          = "invalid"
	codeNotFound         = "not_found"
	codeMethodNotAllowed = "method_not_allowed"
	codeTooLarge         = "too_large"
	codeInternal         = "internal"
)

const messageInternal = "internal error"

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	// Marshaling a struct of strings cannot fail.
	data, _ := json.Marshal(errorBody{Error: errorDetail{Code: code, Message: message, RequestID: requestID(r.Context())}})
	send(w, status, data)
}

func send(w http.ResponseWriter, status int, data []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// A failed write means the client is gone; there is no one to tell.
	_, _ = w.Write(data)
}
