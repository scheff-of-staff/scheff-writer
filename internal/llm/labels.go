package llm

import (
	"context"
	"net/http"

	ul "github.com/scheff-of-staff/scheff-writer/internal/usage"
)

// headers sets what every model call sends: the key, the content type
// and the usage labels ctx carries, as the gateway's headers (the model
// never sees them).
func (c *Client) headers(ctx context.Context, r *http.Request) {
	r.Header.Set("Authorization", "Bearer "+c.APIKey)
	r.Header.Set("Content-Type", "application/json")
	ul.SetHeaders(ctx, r)
}
