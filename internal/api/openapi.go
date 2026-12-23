package api

import (
	_ "embed"
	"net/http"
)

const openAPIRoute = "GET " + apiPath + "/openapi.yaml"

//go:embed openapi.yaml
var openAPIDocument []byte

func (s *server) openAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	// A failed write means the client is gone; there is no one to tell.
	_, _ = w.Write(openAPIDocument)
}
