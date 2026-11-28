package tests

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/griffin/core/internal/config"
	"github.com/griffin/core/internal/database"
	"github.com/griffin/core/internal/manager"
	"github.com/griffin/core/internal/repository"
	"github.com/griffin/core/internal/service"
	"github.com/griffin/core/internal/storage"
	"github.com/griffin/core/internal/system1"
	"github.com/griffin/core/migrations"
)

const (
	TestDBURL     = "postgres://postgres:postgres@localhost:54322/griffin_test?sslmode=disable"
	TestJWTSecret = "test-secret-key-32chars-minimum-length-for-hmac!"
	TestWorkerKey = "test-worker-api-key-secret-12345"
)

type TestEnv struct {
	DB              *database.DB
	TaskRepo        repository.TaskRepository
	ApprovalRepo    repository.ApprovalRepository
	AgentRepo       repository.AgentRepository
	ArtifactRepo    repository.ArtifactRepository
	StorageProvider storage.Provider
	StorageService  *storage.StorageService
	WorkerDefRepo   repository.WorkerDefinitionRepository
	OrchRepo        repository.OrchestrationRepository
	ManagerReg      *manager.Registry
	AgentFactory    *service.AgentFactoryService
	Orchestrator    *service.JJOrchestrator
	Engine          *service.TaskEngine
	Config          *config.Config
	TaskQualityRepo repository.TaskQualityRepository
	RoadblockRepo   repository.RoadblockRepository
	Roadblocks      *service.Roadblocks
}

func SetupTestEnv(t *testing.T) *TestEnv {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	testDBURL := os.Getenv("GRIFFIN_TEST_DB_URL")
	if testDBURL == "" {
		testDBURL = TestDBURL
	}

	db, err := database.Connect(ctx, testDBURL)
	if err != nil {
		t.Fatalf("failed to connect to test database: %v", err)
	}

	// Plain Postgres in tests: use the explicit migrator with the local auth shim.
	if _, err := database.Migrate(ctx, db, migrations.FS, database.MigrateOptions{LocalAuthShim: true}); err != nil {
		t.Fatalf("failed to run migrations on test db: %v", err)
	}

	// Clean tables before running test
	cleanTables(t, db)

	cfg := &config.Config{
		Port:                     8081,
		DatabaseURL:              TestDBURL,
		SupabaseJWTSecret:        TestJWTSecret,
		WorkerAPIKey:             TestWorkerKey,
		Environment:              "test",
		LogLevel:                 "warn",
		LeaseDurationSeconds:     5,
		HeartbeatIntervalSeconds: 1,
		ReaperIntervalSeconds:    2,
		MaxConcurrentWorkers:     2,
	}

	taskRepo := repository.NewPostgresTaskRepository(db.Pool)
	approvalRepo := repository.NewPostgresApprovalRepository(db.Pool)
	agentRepo := repository.NewPostgresAgentRepository(db.Pool)
	artifactRepo := repository.NewPostgresArtifactRepository(db.Pool)
	workerDefRepo := repository.NewPostgresWorkerDefinitionRepository(db.Pool)
	orchRepo := repository.NewPostgresOrchestrationRepository(db.Pool)
	taskQualityRepo := repository.NewPostgresTaskQualityRepository(db.Pool)
	roadblockRepo := repository.NewPostgresRoadblockRepository(db.Pool)
	roadblocks := service.NewRoadblocks(roadblockRepo)

	engine := service.NewTaskEngine(taskRepo, approvalRepo, nil)
	engine.SetQualityScorer(taskQualityRepo, system1.NewScorer())
	mgrReg := manager.NewDefaultRegistry()
	agentFactory := service.NewAgentFactoryService(workerDefRepo, mgrReg, nil)
	orchestrator := service.NewJJOrchestrator(engine, orchRepo, taskRepo, mgrReg, agentFactory, nil, nil)

	mockStorage := storage.NewMockStorageProvider()
	storageSvc := storage.NewStorageService(mockStorage, artifactRepo, "griffin-test-artifacts", nil)

	return &TestEnv{
		DB:              db,
		TaskRepo:        taskRepo,
		ApprovalRepo:    approvalRepo,
		AgentRepo:       agentRepo,
		ArtifactRepo:    artifactRepo,
		StorageProvider: mockStorage,
		StorageService:  storageSvc,
		WorkerDefRepo:   workerDefRepo,
		OrchRepo:        orchRepo,
		ManagerReg:      mgrReg,
		AgentFactory:    agentFactory,
		Orchestrator:    orchestrator,
		Engine:          engine,
		Config:          cfg,
		TaskQualityRepo: taskQualityRepo,
		RoadblockRepo:   roadblockRepo,
		Roadblocks:      roadblocks,
	}
}

func (e *TestEnv) Teardown() {
	if e.DB != nil {
		e.DB.Close()
	}
}

func cleanTables(t *testing.T, db *database.DB) {
	t.Helper()
	// TRUNCATE needs an exclusive lock on every table, so it can wait briefly behind a background
	// worker query from the previous test. A generous limit makes that a short delay, not a failure.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	query := `
		TRUNCATE TABLE 
			delegation_records,
			orchestration_plans,
			orchestrations,
			agent_factory_audits,
			worker_definitions,
			notifications,
			artifacts,
			schedules,
			approvals,
			task_events,
			task_attempts,
			task_dependencies,
			task_quality,
			tasks,
			agents,
			workspaces,
			profiles,
			auth.users
		CASCADE;
	`
	if _, err := db.Pool.Exec(ctx, query); err != nil {
		t.Fatalf("failed to truncate test tables: %v", err)
	}
}

func CreateTestUser(t *testing.T, db *database.DB, email string) uuid.UUID {
	t.Helper()
	userID := uuid.New()
	ctx := context.Background()

	q1 := `INSERT INTO auth.users (id, email) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING;`
	if _, err := db.Pool.Exec(ctx, q1, userID, email); err != nil {
		t.Fatalf("failed to insert auth user: %v", err)
	}

	q2 := `INSERT INTO profiles (id, email, full_name, role) VALUES ($1, $2, 'Test User', 'OWNER') ON CONFLICT (id) DO NOTHING;`
	if _, err := db.Pool.Exec(ctx, q2, userID, email); err != nil {
		t.Fatalf("failed to insert profile: %v", err)
	}

	return userID
}

func GenerateTestJWT(userID uuid.UUID, email string) string {
	claims := jwt.MapClaims{
		"sub":   userID.String(),
		"email": email,
		"role":  "authenticated",
		"aud":   "authenticated",
		"exp":   time.Now().Add(1 * time.Hour).Unix(),
		"iat":   time.Now().Unix(),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenString, _ := token.SignedString([]byte(TestJWTSecret))
	return fmt.Sprintf("Bearer %s", tokenString)
}
