package main

// What the approval card shows besides the question: a picture of the
// spot the action lands on and the control's name.

// approvalTarget is the screen rectangle (x, y, w, h in points) and label
// of what an action is about to touch. A point gets a zero-size rectangle;
// the helper pads it.
func (g *pilotAgent) approvalTarget(name string, a pilotArgs) ([]int, string) {
	if a.ID != nil {
		if n, ok := g.node(*a.ID); ok && len(n.Frame) == 4 && n.Frame[2] > 0 {
			label := n.Label
			if label == "" {
				label = n.Placeholder
			}
			return append([]int{}, n.Frame...), label
		}
	}
	switch name {
	case "click_at", "hover", "drag":
		x, y := a.X, a.Y
		if name == "drag" && a.ToID == nil {
			x, y = a.X2, a.Y2
		}
		if sx, sy, ok := g.toScreen(x, y); ok {
			label := ""
			if name == "click_at" {
				label = g.labelAt(a)
			}
			return []int{int(sx), int(sy), 0, 0}, label
		}
	}
	return nil, ""
}
