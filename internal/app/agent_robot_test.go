package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestAgentRobot(t *testing.T) {
	position := func(frame int, walking bool) int {
		return strings.Index(agentRobot(frame, walking), agentRobotGlyph)
	}
	span := agentRobotTrackWidth - ansi.StringWidth(agentRobotGlyph)

	t.Run("should walk right a cell a frame when it starts", func(t *testing.T) {
		for frame := 0; frame <= span; frame++ {
			if got := position(frame, true); got != frame {
				t.Fatalf("frame %d: at %d", frame, got)
			}
		}
	})

	t.Run("should walk back left when it reaches the right end", func(t *testing.T) {
		if got := position(span+1, true); got != span-1 {
			t.Fatalf("one frame past the end: at %d, want %d", got, span-1)
		}
		if got := position(2*span, true); got != 0 {
			t.Fatalf("a whole round trip ends home: at %d", got)
		}
	})

	t.Run("should keep the track's width when it is drawn at any frame", func(t *testing.T) {
		for frame := range 3 * span {
			if width := ansi.StringWidth(agentRobot(frame, true)); width != agentRobotTrackWidth {
				t.Fatalf("frame %d: width %d", frame, width)
			}
		}
	})

	t.Run("should stand still at the left when the agent is not working", func(t *testing.T) {
		for _, frame := range []int{0, 3, 7} {
			if got := position(frame, false); got != 0 {
				t.Fatalf("frame %d: at %d", frame, got)
			}
		}
	})
}
