// Package router decides how permeable the context membrane is for one
// request.
package router

import (
	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/task"
)

// Decision is the resolved budget policy for a request, including why it
// ended up where it did.
type Decision struct {
	Mode     core.Mode `json:"mode"`
	FillCap  int       `json:"fill_cap"`
	Upgraded bool      `json:"upgraded"`
	Reason   string    `json:"reason"`
}

// Gate resolves the requested mode against the task. A caller may ask for
// maximum savings, but a task that touches authentication, payments or secrets
// is upgraded anyway: the cost of a wrong edit there dwarfs the tokens saved.
func Gate(requested string, t task.Task) Decision {
	mode := core.ParseMode(requested)
	if t.Critical && mode != core.ModeMaxQuality {
		return Decision{
			Mode:     core.ModeMaxQuality,
			FillCap:  core.ModeMaxQuality.FillCap(),
			Upgraded: true,
			Reason:   "critical task (auth, payment or secret handling) overrides the requested mode",
		}
	}
	return Decision{
		Mode:    mode,
		FillCap: mode.FillCap(),
		Reason:  "requested mode",
	}
}
