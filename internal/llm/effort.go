package llm

import "context"

type effortKey struct{}

// WithEffort makes requests streamed with the returned context send effort in
// place of the Client's Effort. Callers use it to change one request (or a
// whole session) without cloning the client and dropping its request trace.
// An empty effort returns ctx unchanged.
func WithEffort(ctx context.Context, effort string) context.Context {
	if effort == "" {
		return ctx
	}
	return context.WithValue(ctx, effortKey{}, effort)
}

// EffortOverride reports the effort WithEffort set on ctx, if any.
func EffortOverride(ctx context.Context) (string, bool) {
	effort, ok := ctx.Value(effortKey{}).(string)
	return effort, ok
}

// effortFor is the reasoning effort a request made with ctx sends.
func (c *Client) effortFor(ctx context.Context) string {
	if effort, ok := EffortOverride(ctx); ok {
		return effort
	}
	return c.Effort
}
