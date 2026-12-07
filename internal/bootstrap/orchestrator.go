package bootstrap

import (
	"context"
	"fmt"
	"log"
)

type Orchestrator struct {
	stages []Stage
}

func NewOrchestrator(stages ...Stage) *Orchestrator {
	return &Orchestrator{stages: stages}
}

func (o *Orchestrator) Run(ctx context.Context) error {
	for _, stage := range o.stages {
		log.Printf("Initializing: %s", stage.Name())
		if err := stage.Initialize(ctx); err != nil {
			return fmt.Errorf("%s failed: %w", stage.Name(), err)
		}
	}
	return nil
}
