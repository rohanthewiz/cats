package app

// paneFillBackend is the optional half of the Backend seam for pane.fill, on the
// agentGridBackend pattern: what a pane fills is a window, so only a backend that
// has windows implements it.
type paneFillBackend interface {
	// SetPaneFill gives a pane the whole of a window, or gives the window its
	// chrome back (pane.fill). Which window is the backend's to say: the issuing
	// one, or for a caller without one the window that is typing into the pane.
	SetPaneFill(r Responder, p FillPaneParams)
}

// setPaneFill runs pane.fill. A backend with no windows says so rather than
// acknowledging a call that did nothing.
func (d *Dispatcher) setPaneFill(p FillPaneParams, r Responder) {
	if fb, ok := d.backend.(paneFillBackend); ok {
		fb.SetPaneFill(r, p)
		return
	}
	r.Fail("filling the window needs a window")
}
