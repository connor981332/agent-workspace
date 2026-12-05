package lanes

// Who may take a next action, as the hook decides it. A person and an agent read the same list:
// an agent knows which steps it may take under its grant, and which wait on the human.
const (
	AuthAnyone       = "anyone"       // a read, or a command that itself refuses what is unsafe
	AuthHousekeeping = "housekeeping" // aw delegate --scope housekeeping, maintenance, pair or the human
	AuthMaintenance  = "maintenance"  // aw delegate (maintenance), pair or the human
	AuthLane         = "lane"         // the lane's own session, or the human
	AuthReview       = "review"       // a reviewed change: a pair session or a lane's merge request
	AuthHuman        = "human"        // a decision only the human makes
)

// NextAction is one supported way past what keeps a lane: what it acts on, the exact command (or ""
// for a step only a person can take), who may run it, and what stays protected meanwhile.
type NextAction struct {
	Blocker   string `json:"blocker"`
	Target    string `json:"target"`
	Command   string `json:"command,omitempty"`
	Authority string `json:"authority"`
	Protects  string `json:"protects"`
}

func (d *Decision) act(blocker, target, command, authority, protects string) {
	d.Actions = append(d.Actions, NextAction{Blocker: blocker, Target: target, Command: command, Authority: authority, Protects: protects})
}
