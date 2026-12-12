package extmsg

import (
	"strings"
	"testing"
)

func stringPtr(value string) *string { return &value }

func TestOpCommandRequestAndParseRoundTrip(t *testing.T) {
	listReq, err := OpCommandRequest(OpCommandActionList, nil)
	if err != nil {
		t.Fatal(err)
	}
	parsedList, err := Parse(listReq)
	if err != nil || parsedList.Command != CommandOpCommand || len(parsedList.Args) != 1 || parsedList.Args[0] != OpCommandActionList || parsedList.HasPayload {
		t.Fatalf("parsed list = %+v %v", parsedList, err)
	}

	createReq, err := OpCommandRequest(OpCommandActionCreate, &OpCommandPayload{
		Name:      stringPtr("test"),
		FileTypes: stringPtr("go"),
		Command:   stringPtr("go test -v {$dpath}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	parsedCreate, err := Parse(createReq)
	if err != nil || !parsedCreate.HasPayload {
		t.Fatalf("parsed create = %+v %v", parsedCreate, err)
	}
	createPayload, err := DecodeOpCommandPayload(OpCommandActionCreate, parsedCreate.Payload)
	if err != nil || *createPayload.Name != "test" || *createPayload.FileTypes != "go" || *createPayload.Command != "go test -v {$dpath}" {
		t.Fatalf("create payload = %+v %v", createPayload, err)
	}

	updateReq, err := OpCommandRequest(OpCommandActionUpdate, &OpCommandPayload{
		TargetName:      "test",
		TargetFileTypes: "go",
		Command:         stringPtr("go test -race {$dpath}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	parsedUpdate, err := Parse(updateReq)
	if err != nil {
		t.Fatal(err)
	}
	updatePayload, err := DecodeOpCommandPayload(OpCommandActionUpdate, parsedUpdate.Payload)
	if err != nil || updatePayload.TargetName != "test" || updatePayload.Name != nil || updatePayload.FileTypes != nil || *updatePayload.Command != "go test -race {$dpath}" {
		t.Fatalf("update payload = %+v %v", updatePayload, err)
	}

	deleteReq, err := OpCommandRequest(OpCommandActionDelete, &OpCommandPayload{
		Name:      stringPtr("test"),
		FileTypes: stringPtr("go"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(deleteReq); err != nil {
		t.Fatal(err)
	}
}

func TestOpCommandParseRejectsBadShapes(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"missing action", "opcmd\n", "one action"},
		{"unknown action", "opcmd run\n", "unknown opcmd action"},
		{"session option", "opcmd --edit-session=s1 list\n", "no session option"},
		{"paths rejected", "opcmd list\nmain.go\n", "no paths"},
		{"list with payload", "opcmd list\n---\n{}\n", "takes no payload"},
		{"create without payload", "opcmd create\n", "JSON payload"},
		{"create bad json", "opcmd create\n---\n{bad\n", "bad opcmd payload"},
		{"create missing command", "opcmd create\n---\n{\"name\":\"test\"}\n", "needs command"},
		{"update missing target", "opcmd update\n---\n{\"command\":\"echo hi\"}\n", "needs targetName"},
		{"update no fields", "opcmd update\n---\n{\"targetName\":\"test\"}\n", "at least one"},
		{"delete missing name", "opcmd delete\n---\n{\"fileTypes\":\"go\"}\n", "needs name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse(%q) = %v, want %q", tc.raw, err, tc.want)
			}
		})
	}
}

func TestOpCommandTimeoutsOrdered(t *testing.T) {
	if OpCommandConfirmWait >= OpCommandWriteTimeout {
		t.Fatalf("OpCommandConfirmWait (%s) must stay below OpCommandWriteTimeout (%s)", OpCommandConfirmWait, OpCommandWriteTimeout)
	}
}
