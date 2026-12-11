package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRootSideEngineStartPath_DoesNotImportEngineInternals(t *testing.T) {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	dir := filepath.Dir(currentFile)

	for _, file := range []string{"engine_control.go", "engine_handlers.go", "engine_mapper.go"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatalf("os.ReadFile(%s) error = %v", file, err)
		}
		source := string(data)
		if strings.Contains(source, "engine/internal/") {
			t.Fatalf("expected %s to avoid engine/internal imports", file)
		}
	}
}

// A request bound to project A must not read project B's run or instance: every
// engine read is scoped to the resolved project and answers 404 for another's.
func TestEngineReadPolicy_ProjectBoundCrossProject(t *testing.T) {
	ctx, platformStore, engineQueries, server, projectAID := setupEngineHandlerTest(t)
	require.NoError(t, publishCheckoutDefinition(ctx, engineQueries))
	projectB, err := platformStore.CreateProject(ctx, "engine-boundary-b-"+uuid.NewString()[:8])
	require.NoError(t, err)

	router := newProjectRouter(server, platformStore)
	suffix := uuid.NewString()
	instanceKey := "boundary-instance-" + suffix
	start := startEngineRunThroughRouter(t, router, projectB.ID, EngineStartRunRequest{
		DefinitionName:    "checkout",
		DefinitionVersion: "v1",
		InstanceKey:       instanceKey,
		RequestKey:        "boundary-request-" + suffix,
	})

	paths := []struct {
		name string
		path string
	}{
		{name: "run", path: "/v1/engine/runs/" + start.RunId.String()},
		{name: "history", path: "/v1/engine/runs/" + start.RunId.String() + "/history"},
		{name: "result", path: "/v1/engine/runs/" + start.RunId.String() + "/result"},
		{name: "pending-work", path: "/v1/engine/runs/" + start.RunId.String() + "/pending-work"},
		{name: "instance", path: "/v1/engine/instances/" + instanceKey},
	}
	for _, target := range paths {
		t.Run(target.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, target.path+"?project_id="+projectAID.String(), nil)
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
		})
	}
}
