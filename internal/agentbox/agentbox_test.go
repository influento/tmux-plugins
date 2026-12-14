package agentbox

import "testing"

func TestInCgroup(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, file, want string }{
		{"a box", "0::/user.slice/user-1000.slice/user@1000.service/agents.slice/agent-42.scope\n", "agent-42.scope"},
		{"an app's scope", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-foot.scope\n", ""},
		{"a scope named agent- elsewhere", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/agent-1.scope\n", ""},
		{"cgroup v1 lines only", "12:cpu:/user.slice\n", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := InCgroup(tt.file); got != tt.want {
				t.Errorf("InCgroup = %q, want %q", got, tt.want)
			}
		})
	}
}
