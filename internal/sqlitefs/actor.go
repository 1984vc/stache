package sqlitefs

import "context"

// Actor describes the authenticated caller for SQLite audit functions
// (stache_actor() and stache_actor_via()). Each SQLite operation opens its
// own driver whose SQL functions capture this actor, so concurrent requests
// can never observe each other's identity.
type Actor struct {
	Email string
	Name  string
	Via   string
}

type actorKey struct{}

// WithActor attaches caller metadata to ctx for SQLite audit functions.
func WithActor(ctx context.Context, actor Actor) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, actorKey{}, actor)
}

// ActorFromContext returns the actor attached to ctx, if any.
func ActorFromContext(ctx context.Context) Actor {
	if ctx == nil {
		return Actor{}
	}
	if a, ok := ctx.Value(actorKey{}).(Actor); ok {
		return a
	}
	return Actor{}
}
