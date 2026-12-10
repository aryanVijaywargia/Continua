package sqlitespike

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/continua-ai/continua/engine/internal/activity"
	"github.com/continua-ai/continua/engine/internal/workflow"
	publicworkflow "github.com/continua-ai/continua/engine/pkg/workflow"
)

// The spike's test workflow: a parent with two activities, a child workflow
// with two activities, a durable timer and a signal.
const (
	OrderWorkflow = "spike.order"
	ShipWorkflow  = "spike.ship"
	PingWorkflow  = "spike.ping"
	StepActivity  = "spike.step"
	Version       = "v1"
)

type OrderInput struct {
	N          int  `json:"n"`
	SleepMS    int  `json:"sleep_ms"`
	WaitSignal bool `json:"wait_signal"`
}

type StepInput struct {
	Step string `json:"step"`
	N    int    `json:"n"`
}

type StepOutput struct {
	Done string `json:"done"`
}

type Approval struct {
	By string `json:"by"`
}

type OrderResult struct {
	Reserved string   `json:"reserved"`
	Shipped  []string `json:"shipped"`
	Approved string   `json:"approved"`
	Charged  string   `json:"charged"`
}

func runOrder(ctx publicworkflow.Context) error {
	var in OrderInput
	if err := ctx.Input(&in); err != nil {
		return err
	}
	var reserved, charged StepOutput
	if err := ctx.Activity("reserve", StepActivity, StepInput{Step: "reserve", N: in.N}, &reserved); err != nil {
		return err
	}
	var shipped []string
	if err := ctx.ChildWorkflow("ship", ShipWorkflow, Version, StepInput{Step: "ship", N: in.N}, &shipped); err != nil {
		return err
	}
	if in.SleepMS > 0 {
		if err := ctx.Sleep("cool-off", time.Duration(in.SleepMS)*time.Millisecond); err != nil {
			return err
		}
	}
	approval := Approval{By: "auto"}
	if in.WaitSignal {
		if err := ctx.ReceiveSignal("approval", &approval); err != nil {
			return err
		}
	}
	if err := ctx.Activity("charge", StepActivity, StepInput{Step: "charge", N: in.N}, &charged); err != nil {
		return err
	}
	return ctx.SetResult(OrderResult{Reserved: reserved.Done, Shipped: shipped, Approved: approval.By, Charged: charged.Done})
}

func runShip(ctx publicworkflow.Context) error {
	var in StepInput
	if err := ctx.Input(&in); err != nil {
		return err
	}
	var pack, label StepOutput
	if err := ctx.Activity("pack", StepActivity, StepInput{Step: "pack", N: in.N}, &pack); err != nil {
		return err
	}
	if err := ctx.Activity("label", StepActivity, StepInput{Step: "label", N: in.N}, &label); err != nil {
		return err
	}
	return ctx.SetResult([]string{pack.Done, label.Done})
}

// runPing waits for one "ping" signal and completes: the wake latency workflow.
func runPing(ctx publicworkflow.Context) error {
	var ping json.RawMessage
	if err := ctx.ReceiveSignal("ping", &ping); err != nil {
		return err
	}
	return ctx.SetResult(ping)
}

// StepCounter counts handler executions per step key, to check at-least-once
// delivery after a crash.
type StepCounter struct {
	mu     sync.Mutex
	counts map[string]int
}

func (c *StepCounter) Count(key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts[key]
}

// Registries returns the spike's workflow and activity registries.
func Registries(counter *StepCounter) (*workflow.Registry, *activity.Registry, error) {
	defs, err := workflow.NewRegistry(
		publicworkflow.Definition{Name: OrderWorkflow, Version: Version, Run: runOrder},
		publicworkflow.Definition{Name: ShipWorkflow, Version: Version, Run: runShip},
		publicworkflow.Definition{Name: PingWorkflow, Version: Version, Run: runPing},
	)
	if err != nil {
		return nil, nil, err
	}
	acts, err := activity.NewRegistry(map[string]activity.Handler{
		StepActivity: func(_ context.Context, raw json.RawMessage) (json.RawMessage, error) {
			var in StepInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			done := fmt.Sprintf("%s-%d", in.Step, in.N)
			if counter != nil {
				counter.mu.Lock()
				if counter.counts == nil {
					counter.counts = map[string]int{}
				}
				counter.counts[done]++
				counter.mu.Unlock()
			}
			return json.Marshal(StepOutput{Done: done})
		},
	})
	if err != nil {
		return nil, nil, err
	}
	return defs, acts, nil
}
