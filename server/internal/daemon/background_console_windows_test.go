//go:build windows

package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/p4cache"
	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestBackgroundCommandsUsePrivateHiddenConsole(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "helper.go")
	bin := filepath.Join(dir, "helper.exe")
	// The same console executable stands in for both CLIs. It checks its own
	// launch and also runs an unmodified child, as a Windows CLI shim would.
	const program = `package main
import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

func main() {
	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	user32 := windows.NewLazySystemDLL("user32.dll")
	var pids [4]uint32
	n, _, _ := kernel32.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	hwnd, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	if visible, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); visible != 0 { panic("console visible") }
	if os.Args[1] == "child" {
		parent, err := strconv.Atoi(os.Args[2])
		if err != nil || n != 2 || !slices.Contains(pids[:2], uint32(parent)) {
			panic(fmt.Sprintf("child did not inherit its parent's console: %d attached, %v", n, pids))
		}
		return
	}
	if n != 1 { panic(fmt.Sprintf("console is shared with the launcher: %d attached", n)) }
	if output, err := exec.Command(os.Args[0], "child", strconv.Itoa(os.Getpid())).CombinedOutput(); err != nil {
		panic(fmt.Sprintf("child: %v: %s", err, output))
	}
	switch {
	case slices.Contains(os.Args, "--version"):
		fmt.Println("1.2.3")
	case slices.Contains(os.Args, "--probe"):
		fmt.Println(os.Getenv("TEST_DSH_PROBE_FRAME"))
	case slices.Contains(os.Args, "info"):
		fmt.Println("... serverCluster test_cluster")
	case slices.Contains(os.Args, "describe"):
		fmt.Print("... change 1001\n... status submitted\n... time 1700000000\n")
	default:
		panic("unexpected command")
	}
}`
	if err := os.WriteFile(source, []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", bin, source).CombinedOutput(); err != nil {
		t.Fatalf("build console fixture: %v\n%s", err, out)
	}

	t.Run("version probe", func(t *testing.T) {
		version, err := agent.DetectVersion(t.Context(), agent.NewCommand(bin, nil))
		if err != nil || version != "1.2.3" {
			t.Fatalf("version probe returned %q: %v", version, err)
		}
	})
	t.Run("DSH profile probe", func(t *testing.T) {
		t.Setenv("DSH_HOME", t.TempDir())
		manifest := dshMulticaProfileManifestPath()
		if err := os.MkdirAll(filepath.Dir(manifest), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, []byte(installedDshProfileManifest()), 0o600); err != nil {
			t.Fatal(err)
		}
		frame, err := json.Marshal(dshProbeFrame{Version: 1, Type: "probe", Runtime: "dsh", ProtocolVersion: agent.DshProtocolVersion})
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("TEST_DSH_PROBE_FRAME", string(frame))
		if got := probeDshMulticaProfile(t.Context(), bin); got.verdict != dshProbeOK {
			t.Fatalf("DSH profile probe: %+v", got)
		}
	})
	t.Run("P4 changelist poll", func(t *testing.T) {
		reports := make(chan p4StatusUpdateRequest, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/daemon/p4/changelists/open":
				_ = json.NewEncoder(w).Encode(p4OpenChangelistsResponse{
					P4Depots:    []P4DepotData{{Port: "p4.example:1666", Depot: "//depot", User: "test-user"}},
					Changelists: []p4OpenChangelist{{ID: "cl-1001", Port: "p4.example:1666", Number: 1001, Status: "pending"}},
				})
			case "/api/daemon/p4/changelists/status":
				var report p4StatusUpdateRequest
				if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
					t.Errorf("decode status report: %v", err)
				}
				reports <- report
				_ = json.NewEncoder(w).Encode(p4StatusUpdateResponse{Updated: len(report.Updates)})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()
		d := &Daemon{
			client: NewClient(server.URL), p4Cache: &p4cache.Cache{P4Path: bin},
			workspaces: map[string]*workspaceState{"workspace": {}},
		}
		d.pollP4ChangelistStatuses(t.Context())
		select {
		case report := <-reports:
			if len(report.Updates) != 1 || report.Updates[0].Status != "submitted" {
				t.Fatalf("unexpected P4 status report: %+v", report)
			}
		default:
			t.Fatal("P4 poll did not report a status")
		}
	})
}
