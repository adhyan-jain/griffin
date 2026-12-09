package tests

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/service"
	"github.com/griffin/core/internal/storage"
)

// A host may suggest an edit in its result. The explicit owner edit path changes the shared record.
func TestDeviceTaskCannotRewriteTheSharedTrackerList(t *testing.T) {
	e := setupHostEnv(t)
	_, laptop := e.register(t, "laptop", "laptop", "agent")
	e.beat(t, laptop, "agent")

	three := "| Company | Role | Deadline |\n|---|---|---|\n| Acme | SDE Intern | 30 Dec 2099 |\n| Old Co | SDE Intern | 10 Nov 2020 |\n| Beta | ML Intern | 5 Jan 2099 |"
	one := "| Company | Role | Deadline |\n|---|---|---|\n| Acme | SDE Intern | 30 Dec 2099 |\n| Beta | ML Intern | 5 Jan 2099 |"

	run := func(title, answer string) string {
		task := e.newTask(t, title)
		code, out := e.do(t, "POST", "/api/v1/host/claim", laptop, nil)
		if code != http.StatusOK {
			t.Fatalf("claim: %d %v", code, out)
		}
		goal, _ := unwrap(out)["task"].(map[string]any)["goal"].(string)
		if code, out := e.do(t, "POST", "/api/v1/host/tasks/"+task.ID.String()+"/complete", laptop,
			map[string]any{"output": map[string]any{"response": answer}}); code != http.StatusOK {
			t.Fatalf("complete: %d %v", code, out)
		}
		return goal
	}
	listText := func() string {
		arts, err := e.StorageService.ListByKind(context.Background(), e.userID, storage.ListKind)
		if err != nil || len(arts) != 1 {
			t.Fatalf("want exactly one shared list, got %d (%v)", len(arts), err)
		}
		text, err := e.StorageService.ReadText(context.Background(), e.userID, arts[0].ID, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}

	run("INTERNSHIP TRACKER (daily 08:00)", "Here is the list:\n\n"+three)
	ctx := context.Background()
	lists := service.TrackerLists{Store: e.StorageService}
	if _, ok, err := lists.ReadList(ctx, e.userID, "internships"); err != nil || ok {
		t.Fatal("one-off completion created a tracker", err)
	}
	if err := lists.WriteList(ctx, e.userID, "internships", three); err != nil {
		t.Fatal(err)
	}

	goal := run("remove the passed internships, i havent applied on any of them", "Removed Old Co.\n\n## Tracker\n\n"+one)
	for _, want := range []string{"Old Co", "Today is", "## Tracker"} {
		if !strings.Contains(goal, want) {
			t.Fatalf("the device must be shown the list and the date; missing %q in %q", want, goal)
		}
	}
	got := listText()
	if got != three {
		t.Fatalf("one-off output changed the owner list: %q", got)
	}
	if err := lists.WriteList(ctx, e.userID, "internships", one); err != nil {
		t.Fatal(err)
	}
	if got := listText(); strings.TrimSpace(got) != one {
		t.Fatalf("owner edit was not saved: %q", got)
	}

}

// "Ready all the A tier internships" is split into one apply task per listing instead of being handed to a device
// as one job that would time out.
func TestABatchApplyRequestIsSplitIntoOneTaskPerListing(t *testing.T) {
	e := setupHostEnv(t)
	_, laptop := e.register(t, "laptop", "laptop", "agent")
	e.beat(t, laptop, "agent")

	table := "| Tier | Company | Role | Deadline | Status |\n|---|---|---|---|---|\n" +
		"| Tier A | Acme | SDE Intern | 2099-12-30 | not_applied |\n" +
		"| Tier A | Beta | ML Intern | 2099-12-30 | approved_submission_unconfirmed |\n" +
		"| Tier B | Gamma | Ops Intern | 2099-12-30 | not_applied |"
	lists := service.TrackerLists{Store: e.StorageService}
	if err := lists.WriteList(context.Background(), e.userID, "internships", table); err != nil {
		t.Fatal(err)
	}

	batch := e.newTask(t, "ready all the internships in list of A tier")
	if code, out := e.do(t, "POST", "/api/v1/host/claim", laptop, nil); code != http.StatusNoContent {
		t.Fatalf("a batch request must be split on the server, not handed to a device: %d %v", code, out)
	}
	got, err := e.Engine.GetTask(context.Background(), batch.ID)
	if err != nil || string(got.Status) != "COMPLETED" || !strings.Contains(string(got.OutputPayload), "1 application tasks") {
		t.Fatalf("the parent must finish with a summary: %v %s %s", err, got.Status, got.OutputPayload)
	}
	all, _ := e.Engine.ListTasks(context.Background(), repository.TaskFilter{UserID: &e.userID, Limit: 50})
	kids := 0
	for _, task := range all {
		if task.ParentID != nil && *task.ParentID == batch.ID && strings.Contains(task.Title, "Acme") {
			kids++
		}
	}
	if kids != 1 {
		t.Fatalf("exactly one apply task (Acme) was expected, got %d", kids)
	}
}
