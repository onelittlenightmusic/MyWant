package mywant

import (
	"context"
	"fmt"
	"time"
)

// pollingAgentTriggerHandler subscribes to EventTypeMonitorAgent and triggers
// this PollingAgent when AgentName matches (or is empty = broadcast).
type pollingAgentTriggerHandler struct {
	pa *PollingAgent
}

func (h *pollingAgentTriggerHandler) GetSubscriberName() string {
	return fmt.Sprintf("polling-agent:%s:monitor-trigger", h.pa.id)
}

// Topic: the wakes of its own want, whichever agent they name (OnEvent
// checks the name: a wake naming none is for all of them).
func (h *pollingAgentTriggerHandler) Topic() (string, string) {
	if h.pa.want == nil {
		return AnyTopic, AnyTopic
	}
	return h.pa.want.Metadata.Name, AnyTopic
}

func (h *pollingAgentTriggerHandler) OnEvent(_ context.Context, event WantEvent) EventResponse {
	mae, ok := event.(*MonitorAgentEvent)
	if !ok {
		return EventResponse{}
	}
	if mae.AgentName != "" && mae.AgentName != h.pa.name {
		return EventResponse{}
	}
	// The subscription system is one for every want (GetSubscriptionSystem):
	// a wake is for the agents of the want that sent it, not every monitor on
	// the board, as it was.
	if h.pa.want != nil && mae.GetSourceName() != h.pa.want.Metadata.Name {
		return EventResponse{}
	}
	h.pa.Trigger()
	return EventResponse{Handled: true}
}

// PollFunc defines the signature for the polling logic.
// It returns shouldStop=true if the monitoring should terminate.
type PollFunc func(ctx context.Context, want *Want) (shouldStop bool, err error)

// PollingAgent implements BackgroundAgent and provides common functionality for background polling.
// It handles lifecycle management, ticker synchronization, and Want cycle wrapping.
type PollingAgent struct {
	id        string
	interval  time.Duration
	poll      PollFunc
	ticker    *time.Ticker
	done      chan struct{}
	trigger   chan struct{} // buffered channel for immediate wakeup
	ctx       context.Context
	cancel    context.CancelFunc
	want      *Want
	name      string // Name used for logging and state dumping
	agentType string // Agent type string recorded in AgentHistoryRing
	execID    string // Execution ID of the "running" entry recorded at start
}

// NewPollingAgent creates a new polling agent.
func NewPollingAgent(id string, interval time.Duration, name string, agentType string, poll PollFunc) *PollingAgent {
	return &PollingAgent{
		id:        id,
		interval:  interval,
		name:      name,
		agentType: agentType,
		poll:      poll,
	}
}

// ID returns the agent's unique identifier.
func (p *PollingAgent) ID() string {
	return p.id
}

// Start begins the monitoring goroutine.
func (p *PollingAgent) Start(ctx context.Context, w *Want) error {
	InfoLog("[PollingAgent:%s] Starting for want %s\n", p.id, w.Metadata.Name)
	p.want = w
	p.ctx, p.cancel = context.WithCancel(ctx)
	p.ticker = time.NewTicker(p.interval)
	p.trigger = make(chan struct{}, 1)
	p.done = make(chan struct{})

	w.GetSubscriptionSystem().Subscribe(EventTypeMonitorAgent, &pollingAgentTriggerHandler{pa: p})

	go func() {
		defer p.ticker.Stop()
		defer close(p.done)

		InfoLog("[PollingAgent:%s] Goroutine started for want %s\n", p.id, w.Metadata.Name)
		p.want.StoreLog("[%s] Starting continuous monitoring for want %s\n", p.name, w.Metadata.Name)

		runPoll := func() {
			if p.want.pausedGlobally() {
				return
			}
			if !p.want.TryStartAgentRun(p.name) {
				return
			}
			p.BeginProgressCycle()
			shouldStop, err := p.poll(p.ctx, p.want)
			p.EndProgressCycle()
			p.want.FinishAgentRun(p.name, false)
			if err != nil {
				p.want.StoreLog("[%s] Error during polling for %s: %v\n", p.name, w.Metadata.Name, err)
				p.want.RecordAgentResult(p.execID, p.name, p.agentType, "error", err.Error())
			}
			if shouldStop {
				p.want.StoreLog("[%s] Termination condition met for %s, stopping monitoring\n", p.name, w.Metadata.Name)
				w.backgroundMutex.Lock()
				delete(w.backgroundAgents, p.id)
				w.backgroundMutex.Unlock()
				p.cancel()
			}
		}

		// Started on a running server — a want restarted, or added — it looks
		// at once, not one interval later: a restart is someone waiting for
		// what it finds. Started with the server, every monitor on the board
		// at once, it waits for its first tick as before (a small Machine
		// would run them all in the same second).
		if time.Since(processStarted) > pollAtOnceAfterStart {
			runPoll()
		}

		for {
			select {
			case <-p.ctx.Done():
				p.want.StoreLog("[%s] Context cancelled, stopping monitoring for %s\n", p.name, w.Metadata.Name)
				return
			case <-p.trigger:
				runPoll()
			case <-p.ticker.C:
				runPoll()
			}
		}
	}()

	return nil
}

// processStarted is when this server started: monitors started in its
// first pollAtOnceAfterStart are the board coming up, not a want restarted.
var processStarted = time.Now()

// pollAtOnceAfterStart: how long after the server starts a new monitor
// still waits for its first tick.
const pollAtOnceAfterStart = 30 * time.Second

// Trigger signals the agent to run its poll function immediately, without
// waiting for the next ticker tick. Non-blocking: skipped if already pending.
func (p *PollingAgent) Trigger() {
	select {
	case p.trigger <- struct{}{}:
	default:
	}
}

// Stop gracefully stops the monitoring.
func (p *PollingAgent) Stop() error {
	if p.want != nil {
		p.want.GetSubscriptionSystem().Unsubscribe(EventTypeMonitorAgent,
			fmt.Sprintf("polling-agent:%s:monitor-trigger", p.id))
	}
	if p.cancel != nil {
		p.cancel()
	}
	if p.done != nil {
		select {
		case <-p.done:
			// Already done
		case <-time.After(1 * time.Second):
			// Timeout waiting for goroutine to stop
		}
	}
	return nil
}

// BeginProgressCycle wraps want execution for proper state management.
func (p *PollingAgent) BeginProgressCycle() {
	if p.want != nil {
		p.want.BeginProgressCycle()
	}
}

// EndProgressCycle dumps agent state changes to the want, and closes the
// want's cycle the poll opened — as ThinkingAgent's does.
//
// What a poll wrote (an MRS skill's mrs_raw_output) becomes the want's fields
// only in the want's EndProgressCycle: the fetchFrom expansion, the final
// result, the answers kept (and those read from a history-from list). Left to
// the want's own loop, a poll that lands after the loop has gone quiet — an
// achieved monitor want run again by hand, its old output still in place, so
// it is achieved again at once — was never expanded: the run's output sat in
// mrs_raw_output while the fields (checked_at, past_reservations, …) kept the
// previous run's, until the next scheduled run.
func (p *PollingAgent) EndProgressCycle() {
	if p.want != nil {
		// Use the agent name or a generic "MonitorAgent" for history tracking
		p.want.DumpStateForAgent(p.name)
		p.want.EndProgressCycle()
	}
}
