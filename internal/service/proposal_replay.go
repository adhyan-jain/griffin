package service

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/griffin/core/internal/repository"
	"time"
)

// ReplayProposalPublications resumes only committed proposal publication intents.
func (e *TaskEngine) ReplayProposalPublications(ctx context.Context, ops *repository.OperationRepository) error {
	source, ok := e.taskRepo.(interface {
		DueProposalPublications(context.Context) ([]uuid.UUID, error)
	})
	if !ok || ops == nil {
		return nil
	}
	ids, err := source.DueProposalPublications(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		task, err := e.taskRepo.GetTaskByID(ctx, id)
		if err != nil {
			return err
		}
		op, err := ops.Claim(ctx, task.UserID, "completion_proposals", id.String(), time.Minute, 10)
		if err != nil {
			return err
		}
		if op == nil {
			continue
		}
		if err := e.createProposals(ctx, id, task.OutputPayload); err != nil {
			return errors.Join(err, ops.Fail(ctx, task.UserID, "completion_proposals", op, 10, err, time.Minute))
		}
		if err := ops.Complete(ctx, task.UserID, "completion_proposals", op); err != nil {
			return err
		}
	}
	return nil
}
