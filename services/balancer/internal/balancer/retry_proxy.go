package balancer

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
)

const maxProxyAttempts = 3

func shouldRetryStatus(code int) bool {
	return code >= 500 && code <= 599
}

func newRecordedResponse() *httptest.ResponseRecorder {
	return httptest.NewRecorder()
}

// copyRecorder flushes a recorded response to the client writer.
func copyRecorder(w http.ResponseWriter, rec *http.Response) {
	for k, vals := range rec.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(rec.StatusCode)
	if rec.Body != nil {
		_, _ = io.Copy(w, rec.Body)
	}
}

// readAndReplaceBody reads the request body once so retries can replay it.
func readAndReplaceBody(r *http.Request) error {
	if r.Body == nil {
		return nil
	}
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(b)), nil
	}
	return nil
}

func cloneRequest(r *http.Request) (*http.Request, error) {
	r2 := r.Clone(r.Context())
	if r.GetBody != nil {
		body, err := r.GetBody()
		if err != nil {
			return nil, err
		}
		r2.Body = body
	}
	return r2, nil
}