package guest

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// The test binary stands in for Ordo's executable: as the init when asked, and as the bridge the
// init starts from it.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == BridgeName {
		fmt.Fprintln(os.Stderr, Bridge(os.Args[1:]))
		os.Exit(1)
	}
	if task := os.Getenv("ORDO_TEST_TASK"); task != "" {
		fmt.Fprintln(os.Stderr, Init([]string{"--", "sh", "-c", task}))
		os.Exit(127)
	}
	os.Exit(m.Run())
}

func initCommand(config, task string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "ORDO_TEST_TASK="+task, Env+"="+config)
	cmd.Stderr = os.Stderr
	return cmd
}

func TestInitDisablesASLRForTheTask(t *testing.T) {
	out, err := initCommand(`{"disable_aslr":true}`, "cat /proc/self/personality").Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != "00040000" {
		t.Fatalf("task personality %q: %v", got, err)
	}
	own, _ := os.ReadFile("/proc/self/personality")
	out, err = initCommand(`{}`, `cat /proc/self/personality; echo "${ORDO_INIT-unset}"`).Output()
	if got := strings.Fields(string(out)); err != nil || len(got) != 2 || got[0] != strings.TrimSpace(string(own)) || got[1] != "unset" {
		t.Fatalf("an init with nothing to do changed the task: %q, %v", out, err)
	}
	if err := Init([]string{"--"}); err == nil {
		t.Fatal("ran an empty command")
	}
}

func TestInitServesPortsBeforeTheTaskStarts(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "socket")
	service, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close() }()
	go func() {
		for {
			conn, err := service.Accept()
			if err != nil {
				return
			}
			go func() {
				line, _ := bufio.NewReader(conn).ReadString('\n')
				_, _ = io.WriteString(conn, "service heard "+line)
				_ = conn.Close()
			}()
		}
	}()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()

	// The task reports its own PID, which is the init's, and waits to be told to end.
	cmd := initCommand(fmt.Sprintf(`{"ports":{"%d":%q}}`, port, socket), "echo $$; read end")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		children, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", cmd.Process.Pid, cmd.Process.Pid))
		for child := range strings.FieldsSeq(string(children)) {
			pid, _ := strconv.Atoi(child)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != strconv.Itoa(cmd.Process.Pid) {
		t.Fatalf("the task must replace the init: %q, %v", line, err)
	}
	// No retry: the port was open before the task printed anything.
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, "the task\n"); err != nil {
		t.Fatal(err)
	}
	if answer, err := io.ReadAll(conn); err != nil || string(answer) != "service heard the task\n" {
		t.Fatalf("answer %q: %v", answer, err)
	}
}
