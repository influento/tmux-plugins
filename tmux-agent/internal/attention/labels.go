package attention

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
)

// Report sets the pane's label from l.Source to l, or clears it when l has
// neither text nor tokens. It writes only when the labels change. The
// caller holds the lock: two reports would race on the one option.
func (c *Core) Report(ctx context.Context, pane string, l Label) error {
	if err := l.Valid(); err != nil {
		return err
	}
	out, err := c.Tmux.Output(ctx, "display-message", "-p", "-t", pane, "#{"+OptLabels+"}"+sep+c.ChangedGuard+sep+c.EventFormat)
	if err != nil {
		return err
	}
	f := split(out, 3) // the last, EventFormat's, can hold sep
	raw := f[0]
	if HasLabel(raw, l, c.now().Unix()) {
		return nil
	}
	labels := ParseLabels(raw, c.now().Unix())
	var was Label
	if i := slices.IndexFunc(labels, func(o Label) bool { return o.Source == l.Source }); i >= 0 {
		was = labels[i]
	}
	labels = withLabel(labels, l)
	args := []string{"set-option", "-pu", "-t", pane, OptLabels}
	if len(labels) > 0 {
		b, err := json.Marshal(labels)
		if err != nil {
			return err
		}
		args = []string{"set-option", "-p", "-t", pane, OptLabels, string(b)}
	}
	if _, err := c.Tmux.Run(ctx, args...); err != nil {
		return err
	}
	if c.ChangedGuard == "" || f[1] != "" {
		c.changed(ctx)
	}
	if c.OnLabel != nil && (was.Text != l.Text || !maps.Equal(was.Tokens, l.Tokens)) {
		c.OnLabel(LabelChange{Pane: pane, From: was, To: l, Info: f[2]})
	}
	return nil
}
