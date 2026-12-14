package agentbox

import "testing"

func TestInCgroup(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, file, want string }{
		{"a box", "/user.slice/user-1000.slice/user@1000.service/agents.slice/agent-42.scope", "agent-42.scope"},
		{"a cgroup below a box", "/user.slice/user-1000.slice/user@1000.service/agents.slice/agent-42.scope/sub", "agent-42.scope"},
		{"an app's scope", "/user.slice/user-1000.slice/user@1000.service/app.slice/app-foot.scope", ""},
		{"a scope named agent- elsewhere", "/user.slice/user-1000.slice/user@1000.service/app.slice/agent-1.scope", ""},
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
