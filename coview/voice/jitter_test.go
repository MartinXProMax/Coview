package voice

import (
	"fmt"
	"testing"
)

// run pushes the packets of each step, then pops once, and returns what played as a string:
// a sequence number for a packet, F for one rebuilt from FEC, L for one filled in, . for quiet.
func run(j *jitter, steps [][]uint16) string {
	var out string
	for _, step := range steps {
		for _, s := range step {
			j.push(s, []byte{byte(s >> 8), byte(s)})
		}
		switch k, p := j.pop(); k {
		case playPacket:
			out += fmt.Sprint(uint16(p[0])<<8|uint16(p[1])) + " "
		case playFEC:
			out += "F "
		case playLoss:
			out += "L "
		default:
			out += ". "
		}
	}
	return out
}

func TestJitter(t *testing.T) {
	for _, c := range []struct {
		name  string
		steps [][]uint16
		want  string
	}{
		{"steady", [][]uint16{{1}, {2}, {3}, {4}, {5}, {}, {}}, ". 1 2 3 4 5 L "},
		{"reordered", [][]uint16{{2}, {1}, {3}, {4}, {}, {}}, ". 1 2 3 4 L "},
		{"lost, FEC from the next", [][]uint16{{1}, {2}, {4}, {5}, {6}, {}, {}}, ". 1 2 F 4 5 6 "},
		{"lost twice", [][]uint16{{1}, {2}, {5}, {6}, {}, {}, {}}, ". 1 2 L F 5 6 "},
		{"talk spurt ends", [][]uint16{{1}, {2}, {}, {}, {}, {}, {}, {}}, ". 1 2 L L L . . "},
		{"next talk spurt", [][]uint16{{1}, {2}, {}, {}, {}, {}, {}, {30}, {31}, {32}}, ". 1 2 L L L . . 30 31 "},
		{"burst catches up", [][]uint16{{1}, {2, 3, 4, 5, 6, 7}, {8}, {9}}, ". 4 5 6 "},
		{"reconnected", [][]uint16{{1}, {2}, {3}, {40000}, {40001}, {40002}}, ". 1 2 . 40000 40001 "},
	} {
		if got := run(newJitter(), c.steps); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestJitterLateWaitsLonger(t *testing.T) {
	j := newJitter()
	run(j, [][]uint16{{1}, {2}, {}, {}, {3}}) // 3 came after its turn
	if j.target != jitterMin+1 || j.late != 1 {
		t.Fatalf("target %d late %d, want %d and 1", j.target, j.late, jitterMin+1)
	}
}
