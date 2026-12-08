package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestAgentSwimmer(t *testing.T) {
	const length = 20
	span := length - agentSwimmerWidth

	t.Run("should swim right a cell a frame, stroking with alternate arms, when it starts", func(t *testing.T) {
		for frame := 0; frame < span; frame++ {
			position, shape := agentSwimmer(frame, true, length)
			if position != frame || shape != agentSwimmerRight[frame%2] {
				t.Fatalf("frame %d: at %d as %q", frame, position, shape)
			}
		}
	})

	t.Run("should turn and swim back left when it reaches the right end", func(t *testing.T) {
		position, shape := agentSwimmer(span, true, length)
		if position != span || shape != agentSwimmerLeft[span%2] {
			t.Fatalf("at the end: at %d as %q", position, shape)
		}
		if position, _ := agentSwimmer(2*span, true, length); position != 0 {
			t.Fatalf("a whole round trip ends home: at %d", position)
		}
	})

	t.Run("should take the same cells in every shape so the border never shifts", func(t *testing.T) {
		for _, shape := range append(append(agentSwimmerRight[:], agentSwimmerLeft[:]...), agentSwimmerStill) {
			if width := ansi.StringWidth(shape); width != agentSwimmerWidth {
				t.Fatalf("%q is %d wide", shape, width)
			}
		}
	})

	t.Run("should fill exactly the border's length when the track is drawn", func(t *testing.T) {
		for frame := range 3 * span {
			track := ansi.Strip(agentSwimTrack(frame, true, length))
			if ansi.StringWidth(track) != length || !strings.Contains(track, "[•]") {
				t.Fatalf("frame %d: %q", frame, track)
			}
		}
	})

	t.Run("should float still at the left when the agents are quiet", func(t *testing.T) {
		for _, frame := range []int{0, 3, 7} {
			if position, shape := agentSwimmer(frame, false, length); position != 0 || shape != agentSwimmerStill {
				t.Fatalf("frame %d: at %d as %q", frame, position, shape)
			}
		}
	})

	t.Run("should leave a plain border when it is too short for the swimmer", func(t *testing.T) {
		if track := ansi.Strip(agentSwimTrack(0, true, agentSwimmerWidth-1)); track != strings.Repeat("─", agentSwimmerWidth-1) {
			t.Fatalf("got %q", track)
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
