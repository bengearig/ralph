package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

func (s *server) writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		s.log.ErrorContext(r.Context(), "encode response", "error", err, "request_id", requestID(r.Context()))
		writeError(w, r, http.StatusInternalServerError, codeInternal, messageInternal)
		return
	}
	send(w, status, data)
}

// decodeJSON reads the request body into dst. When it returns false it has
// already written the error response.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	err := readJSON(r, dst)
	if err == nil {
		return true
	}
	if tooLarge, ok := errors.AsType[*http.MaxBytesError](err); ok {
		writeError(w, r, http.StatusRequestEntityTooLarge, codeTooLarge,
			fmt.Sprintf("request body is larger than %d bytes (server.max_body_bytes)", tooLarge.Limit))
		return false
	}
	writeError(w, r, http.StatusBadRequest, codeInvalid, err.Error())
	return false
}

// peekBody reports whether the request has a body, leaving it to be read.
func peekBody(r *http.Request) (bool, error) {
	if r.Body == nil {
		return false, nil
	}
	br := bufio.NewReader(r.Body)
	r.Body = struct {
		io.Reader
		io.Closer
	}{br, r.Body}
	switch _, err := br.Peek(1); {
	case err == nil:
		return true, nil
	case errors.Is(err, io.EOF):
		return false, nil
	default:
		return false, fmt.Errorf("read request body: %w", err)
	}
}

func readJSON(r *http.Request, dst any) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errors.New("Content-Type must be application/json")
	}
	var data []byte
	if r.Body != nil {
		// The whole body is read first so that an oversized one is reported as
		// such, whatever it holds.
		if data, err = io.ReadAll(r.Body); err != nil {
			return fmt.Errorf("read request body: %w", err)
		}
	}
	switch string(bytes.TrimSpace(data)) {
	case "":
		return errors.New("request body is empty")
	case "null":
		// Unmarshaling null leaves dst untouched without an error.
		return errors.New("request body must not be null")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return decodeError(err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("invalid request body: data after the JSON value")
	}
	return nil
}

// decodeError words a decoding failure without the Go type names.
func decodeError(err error) error {
	if wrongType, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		if wrongType.Field == "" {
			return errors.New("invalid request body: wrong JSON type")
		}
		return fmt.Errorf("invalid request body: wrong type for field %q", wrongType.Field)
	}
	return fmt.Errorf("invalid request body: %s", strings.TrimPrefix(err.Error(), "json: "))
}
