package tui

// diagramHint is the header-like row drawn above a Mermaid diagram — a diagram
// block's source, or an Excerpt of a diagram file — saying its drawing is in
// the browser (#195). It is decor, no cursor line: the cursor passes it by, and
// nothing can select, copy or anchor it. The browser opens only on p. Like a
// file header it is one row, cut to the pane's width.
func diagramHint(width int) string {
	return dimSt.Render(truncateTo("  Mermaid diagram · p to open in browser", width))
}
