package vertex

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"cloud.google.com/go/auth"
	"google.golang.org/genai"

	"github.com/bengearig/ralph/internal/embed"
)

const (
	msgCredentials = "could not use Google credentials: set up Application Default Credentials " +
		"(`gcloud auth application-default login` or GOOGLE_APPLICATION_CREDENTIALS)"
	msgDenied = "Google denied access: check the credentials, that aiplatform.googleapis.com is enabled " +
		"and that the account has roles/aiplatform.user"
	msgNoModel = "the model is not available for the configured project and location: " +
		"check embeddings.vertex.project and embeddings.vertex.location"
	msgQuota    = "rate limit or quota exceeded, try again later"
	msgRejected = "Google rejected the request; if a text is too long, lower embeddings.chunk.max_chars " +
		"and run `ralph index --rebuild` (for a server, `ralph server reindex --all`)"
	msgUnavailable = "Vertex AI is unavailable, try again later"
	msgUnreachable = "could not reach Vertex AI, check the network and try again"
)

// failure is an Embed error. Its message reaches every client of a hosted
// server, so the cause is for the log only and is not wrapped.
type failure struct {
	message string
	cause   error
	ctxErr  error
}

func fail(ctx context.Context, message string, cause error) error {
	return &failure{message: message, cause: cause, ctxErr: ctx.Err()}
}

func (f *failure) Error() string {
	s := embed.ErrUnavailable.Error() + ": vertex: " + f.message
	if f.ctxErr != nil {
		s += ": " + f.ctxErr.Error()
	}
	return s + "; the log has the details"
}

func (f *failure) Unwrap() []error {
	if f.ctxErr != nil {
		return []error{embed.ErrUnavailable, f.ctxErr}
	}
	return []error{embed.ErrUnavailable}
}

// credentialsMessage describes a failure to create the client or to get a
// token.
func credentialsMessage(ctx context.Context, err error) string {
	var urlErr *url.Error
	var authErr *auth.Error
	if ctx.Err() != nil || errors.As(err, &urlErr) || errors.As(err, &authErr) && authErr.Temporary() {
		return msgUnreachable
	}
	return msgCredentials
}

func requestMessage(err error) string {
	var e genai.APIError
	if !errors.As(err, &e) {
		return msgUnreachable
	}
	switch {
	case e.Code == http.StatusBadRequest:
		return msgRejected
	case e.Code == http.StatusUnauthorized || e.Code == http.StatusForbidden:
		return msgDenied
	case e.Code == http.StatusNotFound:
		return msgNoModel
	case e.Code == http.StatusTooManyRequests:
		return msgQuota
	case e.Code >= http.StatusInternalServerError:
		return msgUnavailable
	}
	return msgUnreachable
}
