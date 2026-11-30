package cli

import (
	"context"
	"io"
	"net/http"
)

// PutAssetPart streams a bounded file section; no full-file buffer is created.
func (c *APIClient) PutAssetPart(ctx context.Context, path, digest string, size int64, body io.Reader) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	c.setHeaders(req)
	req.ContentLength = size
	if size == 0 {
		req.Body = http.NoBody
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Asset-Part-SHA256", digest)
	resp, err := c.HTTPClient.Do(req)
	if err = wrapTransport(req, err); err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return newHTTPError(http.MethodPut, path, resp)
	}
	return nil
}
