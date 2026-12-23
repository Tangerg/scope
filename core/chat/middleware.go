package chat

import "slices"

type CallMiddleware func(next Model) Model

type StreamMiddleware func(next Streamer) Streamer

// Wrap composes middlewares around model. The first is the outermost, and nil
// entries are skipped.
func Wrap(model Model, middlewares ...CallMiddleware) Model {
	return compose(model, middlewares)
}

// WrapStream composes middlewares around streamer in the same order as [Wrap].
func WrapStream(streamer Streamer, middlewares ...StreamMiddleware) Streamer {
	return compose(streamer, middlewares)
}

func compose[T any, M ~func(T) T](endpoint T, middlewares []M) T {
	wrapped := endpoint
	for _, middleware := range slices.Backward(middlewares) {
		if middleware != nil {
			wrapped = middleware(wrapped)
		}
	}
	return wrapped
}
