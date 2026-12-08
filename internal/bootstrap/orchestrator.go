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
	initialized := []Stage{}

	for _, stage := range o.stages {
		log.Printf("Initializing: %s", stage.Name())
		if err := stage.Initialize(ctx); err != nil {
			// Rollback: cleanup all successfully initialized stages in reverse order
			log.Printf("Stage %s failed, rolling back %d initialized stages", stage.Name(), len(initialized))
			for i := len(initialized) - 1; i >= 0; i-- {
				cleanupStage := initialized[i]
				log.Printf("Cleaning up: %s", cleanupStage.Name())
				if cleanupErr := cleanupStage.Cleanup(ctx); cleanupErr != nil {
					log.Printf("Cleanup failed for %s: %v", cleanupStage.Name(), cleanupErr)
					// Continue cleanup even if one fails
				}
			}
			return fmt.Errorf("%s failed: %w", stage.Name(), err)
		}
		initialized = append(initialized, stage)
	}
	return nil
}
