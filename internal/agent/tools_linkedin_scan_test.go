package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/griffin/core/internal/domain"
)

type fakeScheduleCreator struct {
	fakeRoutines
	created []*domain.Schedule
}

func (f *fakeScheduleCreator) CreateSchedule(_ context.Context, s *domain.Schedule) (*domain.Schedule, error) {
	f.created = append(f.created, s)
	f.list = append(f.list, s)
	return s, nil
}

func TestScheduleLinkedInScanTool_CreatesDailyRoutineAndQueuesNow(t *testing.T) {
	routs := &fakeScheduleCreator{}
	tasks := &fakeTasks{}
	tool := scheduleLinkedInScanTool(Deps{Routines: routs, Tasks: tasks})

	out, err := tool.Run(context.Background(), &Call{UserID: uuid.New()}, json.RawMessage(`{"minutes":10,"run_now":true}`))
	require.NoError(t, err)
	assert.Contains(t, out.Text, "Scheduled 'Daily LinkedIn scan'")
	assert.Contains(t, out.Text, "Queued immediate LinkedIn scan task")
	assert.True(t, out.Wake)
	require.Len(t, routs.created, 1)
	assert.Equal(t, "0 10 * * *", routs.created[0].CronExpression)
	assert.Equal(t, "Asia/Kolkata", routs.created[0].Timezone)
	require.Len(t, tasks.created, 1)
}
