package coverage_test

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/rogpeppe/go-internal/txtar"
)

const (
	// firstEphemeral is where Linux starts taking ports for outbound connections (macOS starts at
	// 49152). Such a port cannot be listened on, during the connection and for a while after it, and
	// nothing is seen listening there.
	firstEphemeral = 32768
	// rehearsalOffset is what aw rehearse adds to a lane's ports in its throwaway copy.
	rehearsalOffset = 20000
)

// inEphemeralRange are scenarios written before the rule, which may fail when a connection holds
// their port. Do not add to it.
var inEphemeralRange = []string{
	"broker/owner-port-counts",
	"broker/owner-port-offset",
	"broker/serve-real-http",
	"procs/serve-waits-for-listener",
}

var portFlag = regexp.MustCompile(`awtest-server -port (\d+)`)

// listeningPorts returns the ports a scenario's servers may listen on: every seat's, the owner's,
// the same in a rehearsal's throwaway copy, and those the scenario starts itself. It returns none
// for a scenario that runs no real server.
func listeningPorts(t *testing.T, name string, data []byte) []int {
	t.Helper()
	text := string(data)
	if !strings.Contains(text, "awtest-server") {
		return nil
	}
	ports := map[int]bool{}
	for _, m := range portFlag.FindAllStringSubmatch(text, -1) {
		p, _ := strconv.Atoi(m[1])
		ports[p] = true
	}
	for _, f := range txtar.Parse(data).Files {
		if !strings.HasSuffix(f.Name, ".toml") {
			continue
		}
		var c struct {
			Lanes struct {
				Stride int `toml:"port_stride"`
			} `toml:"lanes"`
			Ports struct {
				Offset int `toml:"offset"`
			} `toml:"ports"`
			Projects map[string]struct {
				Servers map[string]struct {
					Port      int `toml:"port"`
					OwnerPort int `toml:"owner_port"`
				} `toml:"servers"`
			} `toml:"projects"`
			Resources map[string]struct {
				Capacity int `toml:"capacity"`
			} `toml:"resources"`
		}
		if err := toml.Unmarshal(f.Data, &c); err != nil {
			t.Fatalf("%s: %s: %v", name, f.Name, err)
		}
		stride := c.Lanes.Stride
		if stride == 0 {
			stride = 100 // aw's default
		}
		seats := 2 // aw rehearse claims two lanes, whether or not a resource is declared
		for _, r := range c.Resources {
			seats = max(seats, r.Capacity)
		}
		for _, p := range c.Projects {
			for _, s := range p.Servers {
				if s.OwnerPort != 0 {
					ports[s.OwnerPort] = true
				}
				if s.Port == 0 {
					continue
				}
				for seat := range seats + 1 {
					port := s.Port + stride*seat
					ports[port+c.Ports.Offset] = true
					if strings.Contains(text, "aw rehearse") {
						ports[port+rehearsalOffset] = true
					}
				}
			}
		}
	}
	var out []int
	for p := range ports {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// TestScenarioPorts keeps scenarios, which run in parallel, from failing over a port: no two may
// listen on the same one, and none may use a port the system gives to outbound connections.
func TestScenarioPorts(t *testing.T) {
	_, all, _ := load(t)
	usedBy := map[int]string{}
	listening := 0
	for _, sc := range all {
		data, err := os.ReadFile(sc.Path)
		if err != nil {
			t.Fatal(err)
		}
		ports := listeningPorts(t, sc.Name, data)
		if len(ports) > 0 {
			listening++
		}
		for _, p := range ports {
			if other := usedBy[p]; other != "" {
				t.Errorf("%s and %s both listen on port %d: give each its own ports, counting every seat (port + stride × seat)", other, sc.Name, p)
			}
			usedBy[p] = sc.Name
		}
		if high := len(ports) > 0 && ports[len(ports)-1] >= firstEphemeral; high != slices.Contains(inEphemeralRange, sc.Name) {
			if high {
				t.Errorf("%s may listen on port %d, which the system gives to outbound connections: stay below %d, and below %d before the offset aw rehearse adds",
					sc.Name, ports[len(ports)-1], firstEphemeral, firstEphemeral-rehearsalOffset)
			} else {
				t.Errorf("%s is no longer in the ephemeral range: take it off inEphemeralRange", sc.Name)
			}
		}
	}
	if listening < 5 {
		t.Fatalf("found only %d scenarios with servers", listening)
	}
}

func TestListeningPortsCountsSeats(t *testing.T) {
	got := listeningPorts(t, "x", []byte(`exec aw serve stack
-- start.sh --
awtest-server -port 5000 &
-- workspace.toml --
[ports]
offset = 7
[projects.web.servers.app]
port = 1000
owner_port = 1050
[resources.stack]
capacity = 3
`))
	if want := []int{1007, 1050, 1107, 1207, 1307, 5000}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
