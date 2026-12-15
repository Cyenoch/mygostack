package persist

type settings struct{ withoutWatch bool }

// Option controls external invalidation for a platform backend.
type Option func(*settings)

// WithoutWatch disables external change notifications, for example when
// running a headless process without the MyGo application event loop.
func WithoutWatch() Option { return func(s *settings) { s.withoutWatch = true } }
func configure(opts []Option) settings {
	var s settings
	for _, opt := range opts {
		opt(&s)
	}
	return s
}
