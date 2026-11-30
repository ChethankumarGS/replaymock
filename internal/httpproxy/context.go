package httpproxy

import (
	"context"
	"net/http"
)

// captured carries a request's pre-read body from ServeHTTP (where the body
// is available) to ModifyResponse (where it is not), per request.
type captured struct {
	req  *http.Request
	body []byte
}

type ctxKey struct{}

func withCaptured(ctx context.Context, c *captured) context.Context {
	return context.WithValue(ctx, ctxKey{}, c)
}

func fromCaptured(ctx context.Context) *captured {
	c, _ := ctx.Value(ctxKey{}).(*captured)
	return c
}
