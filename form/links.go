package form

import (
	"slices"
	"weak"
)

// A detached row keeps only enough information to reconnect on Append or Reset.
type links struct {
	detached                     bool
	sources, listeners           []*links
	savedSources, savedListeners []weak.Pointer[links]
	field                        interface {
		onDependencyChanged()
		invalidate()
	}
}

func (l *links) connect(listener *links) {
	if l == listener || slices.Contains(l.listeners, listener) {
		return
	}
	// Keep the weak edge on the endpoint that will be restored last.
	if l.detached {
		l.savedListeners = append(l.savedListeners, weak.Make(listener))
		return
	}
	if listener.detached {
		listener.savedSources = append(listener.savedSources, weak.Make(l))
		return
	}
	l.listeners = append(l.listeners, listener)
	listener.sources = append(listener.sources, l)
}

func (l *links) detach() {
	l.detached = true
	for _, src := range l.sources {
		src.listeners = slices.DeleteFunc(src.listeners, func(v *links) bool { return v == l })
		l.savedSources = append(l.savedSources, weak.Make(src))
	}
	for _, dst := range l.listeners {
		dst.sources = slices.DeleteFunc(dst.sources, func(v *links) bool { return v == l })
		l.savedListeners = append(l.savedListeners, weak.Make(dst))
	}
	l.sources, l.listeners = nil, nil
}

func (l *links) restore() {
	l.detached = false
	for _, w := range l.savedSources {
		if src := w.Value(); src != nil {
			src.connect(l)
		}
	}
	for _, w := range l.savedListeners {
		if dst := w.Value(); dst != nil {
			l.connect(dst)
			if !dst.detached {
				dst.field.invalidate()
			}
		}
	}
	l.savedSources, l.savedListeners = nil, nil
}

func (l *links) notify() {
	for _, listener := range slices.Clone(l.listeners) {
		listener.field.onDependencyChanged()
	}
}

func (l *links) invalidateListeners() {
	for _, dst := range l.listeners {
		dst.field.invalidate()
	}
}
