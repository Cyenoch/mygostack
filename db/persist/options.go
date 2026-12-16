package persist

type settings struct {
	withoutWatch bool
	storeName    string
}

// Option configures a persistence backend.
type Option func(*settings)

// WithStoreName selects an OpenApp store by name (up to 128 ASCII characters).
// On native platforms this names the directory containing the per-key JSON files.
func WithStoreName(name string) Option { return func(s *settings) { s.storeName = name } }

// WithoutWatch disables external change notifications, for example when
// running a headless process without the MyGo application event loop.
func WithoutWatch() Option { return func(s *settings) { s.withoutWatch = true } }
func configure(opts []Option) settings {
	s := settings{storeName: "preferences"}
	for _, opt := range opts {
		opt(&s)
	}
	return s
}
