package authctx

import "context"

type userIDContextKey struct{}
type collectionContextKey struct{}

func WithAuth(ctx context.Context, userID string, collection string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}

	ctx = context.WithValue(ctx, userIDContextKey{}, userID)
	ctx = context.WithValue(ctx, collectionContextKey{}, collection)
	return ctx
}

func UserID(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}

	value, ok := ctx.Value(userIDContextKey{}).(string)
	if !ok || value == "" {
		return "", false
	}

	return value, true
}

func Collection(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}

	value, ok := ctx.Value(collectionContextKey{}).(string)
	if !ok || value == "" {
		return "", false
	}

	return value, true
}
