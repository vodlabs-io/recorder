package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// maxSignedReply bounds what DoSigned reads of an answer.
const maxSignedReply = 4 << 20

// APIError is an answer outside 2xx from the cloud API. Code and Message come
// from its JSON body when it has one; Body keeps the start of the body for
// answers that carry more (a 409 naming the current generation, say).
type APIError struct {
	Status  int
	Code    string
	Message string
	Body    []byte
}

func (e *APIError) Error() string {
	switch {
	case e.Code != "" && e.Message != "":
		return e.Code + ": " + e.Message
	case e.Code != "":
		return e.Code
	default:
		return fmt.Sprintf("the cloud answered %d", e.Status)
	}
}

// DoSigned sends one NKey-signed request to the cloud API, as this recorder,
// and decodes a 2xx JSON answer into out (unless out is nil). Anything else
// is an *APIError. It is for recorder-only features (the account link and
// Sharing) that live in their own packages, so this package, which the Fleet
// carries too, holds only the signing.
func (c *Client) DoSigned(ctx context.Context, method, endpoint, contentType string, body []byte, out any) error {
	if c.isBlocked() {
		return errBlocked
	}
	clientID := c.ClientID()
	if clientID == "" {
		return fmt.Errorf("this recorder has not registered with the cloud yet")
	}
	req, err := http.NewRequestWithContext(ctx, method, apiBaseURL+endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("X-Timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	c.setClientHeaders(req)
	req.Header.Set("X-Client-ID", clientID)
	if err := c.signRequest(req, body); err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	c.noteResponse(ctx, resp)
	if c.isBlocked() {
		return errBlocked
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSignedReply))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		apiErr := &APIError{Status: resp.StatusCode, Body: raw}
		var parsed struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &parsed) == nil {
			apiErr.Code, apiErr.Message = parsed.Error, parsed.Message
		}
		return apiErr
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}
