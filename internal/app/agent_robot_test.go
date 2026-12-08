package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestAgentRobot(t *testing.T) {
	position := func(frame int, walking bool) int {
		head, _ := agentRobotRows(frame, walking)
		return strings.Index(head, agentRobotHead)
	}
	span := agentRobotTrackWidth - ansi.StringWidth(agentRobotHead)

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
			head, feet := agentRobotRows(frame, true)
			for _, row := range []string{head, feet} {
				if width := ansi.StringWidth(row); width != agentRobotTrackWidth {
					t.Fatalf("frame %d: %q is %d wide", frame, row, width)
				}
			}
		}
	})

	t.Run("should step its feet under its head when it walks", func(t *testing.T) {
		for frame := range 2 * span {
			head, feet := agentRobotRows(frame, true)
			if at := strings.Index(head, agentRobotHead); strings.Index(feet, agentRobotFeet[frame%2]) != at {
				t.Fatalf("frame %d: head at %d, feet %q", frame, at, feet)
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

func TestAgentThinkingRobot(t *testing.T) {
	t.Run("should keep its eyes open when it is not the blink frame", func(t *testing.T) {
		for frame := range agentRobotBlinkEvery - 1 {
			if got := agentThinkingRobot(frame); got != agentRobotAwake {
				t.Fatalf("frame %d: %q", frame, got)
			}
		}
	})

	t.Run("should blink once every cycle when it reaches the blink frame", func(t *testing.T) {
		if got := agentThinkingRobot(agentRobotBlinkEvery - 1); got != agentRobotBlinking {
			t.Fatalf("got %q", got)
		}
		if got := agentThinkingRobot(2*agentRobotBlinkEvery - 1); got != agentRobotBlinking {
			t.Fatalf("the next cycle blinks too: %q", got)
		}
	})

	t.Run("should stand in one place when it blinks", func(t *testing.T) {
		if ansi.StringWidth(agentRobotAwake) != ansi.StringWidth(agentRobotBlinking) {
			t.Fatal("open and shut eyes take the same cells, so the robot never moves")
		}
	})
}
