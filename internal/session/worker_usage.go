package session

import "math"

// WorkerUsage tracks only work done outside the session writer. Charges can
// arrive while the writer is idle, or between building and appending a
// checkpoint. The cumulative subtotal in the checkpoint tells a reader how
// much is already included, without changing the parent's context or turn.
type WorkerUsage struct {
	Usage
	Bash      int  `json:"bash_calls"`
	Reasoning int  `json:"reasoning_tokens"`
	Unknown   bool `json:"unknown_cost,omitempty"`
}

func (s State) Charges() WorkerUsage {
	return WorkerUsage{Usage: s.Usage, Bash: s.Bash, Reasoning: s.Reasoning, Unknown: !s.Known}
}

func (u WorkerUsage) Since(prev WorkerUsage) WorkerUsage {
	return WorkerUsage{Usage: Usage{
		Calls: max(0, u.Calls-prev.Calls), Tools: max(0, u.Tools-prev.Tools),
		Input: max(0, u.Input-prev.Input), Cached: max(0, u.Cached-prev.Cached),
		Written: max(0, u.Written-prev.Written), Output: max(0, u.Output-prev.Output),
		Cost:         max(0, math.RoundToEven((u.Cost-prev.Cost)*1e6)/1e6),
		MissingCache: u.MissingCache && !prev.MissingCache, MissingTokens: u.MissingTokens && !prev.MissingTokens,
	}, Bash: max(0, u.Bash-prev.Bash), Reasoning: max(0, u.Reasoning-prev.Reasoning), Unknown: u.Unknown && !prev.Unknown}
}

func (u *WorkerUsage) Add(v WorkerUsage) {
	u.Calls += v.Calls
	u.Tools += v.Tools
	u.Input += v.Input
	u.Cached += v.Cached
	u.Written += v.Written
	u.Output += v.Output
	u.Bash += v.Bash
	u.Reasoning += v.Reasoning
	u.Cost = math.RoundToEven((u.Cost+v.Cost)*1e6) / 1e6
	u.Unknown = u.Unknown || v.Unknown
	u.MissingTokens = u.MissingTokens || v.MissingTokens
	u.MissingCache = u.MissingCache || v.MissingCache
}

func (s *State) addCharges(delta WorkerUsage) {
	u := s.Charges()
	u.Add(delta)
	s.Usage, s.Bash, s.Reasoning, s.Known = u.Usage, u.Bash, u.Reasoning, !u.Unknown
}

func (s *State) AddWorkers(delta WorkerUsage) {
	s.addCharges(delta)
	s.Workers.Add(delta)
}

func (s *State) IncludeWorkers(total WorkerUsage) {
	s.AddWorkers(total.Since(s.Workers))
}
