package main

import (
	"os"
	"strconv"
	"testing"
)

func TestWatchMatchesUserServiceRatherThanParentManager(t *testing.T) {
	uid := strconv.Itoa(os.Getuid())
	parent := "/user.slice/user-" + uid + ".slice/user@" + uid + ".service"
	group := parent + "/app.slice/pitakt-native.service"
	const own = "user:pitakt-native.service"
	name := serviceNameInGroup(group)
	if name != own || serviceNameInGroup(parent+"/app.slice/terminal.scope") != "" ||
		serviceNameInGroup("/user.slice/user-"+uid+"5.slice/user@"+uid+"5.service/app.slice/other.service") != "" {
		t.Fatal("cgroup lookup did not distinguish the user's service, a scope and another user")
	}
	wrapper := "user@" + uid + ".service"
	if got := watchedService(group, name, []string{wrapper}, map[string]string{wrapper: parent}); got != "" {
		t.Fatal("watch state inherited the parent systemd manager")
	}
	if got := watchedService(group, name, []string{wrapper, own}, map[string]string{wrapper: parent, own: group}); got != own {
		t.Fatal("watch state did not select the user service")
	}
	if own := serviceNameInGroup("/system.slice/daemon.service"); own != "daemon.service" {
		t.Fatal("system service lookup changed")
	}
	if !validWatchedUnit(own) || validWatchedUnit("user:user:pitakt-native.service") {
		t.Fatal("invalid validation of the user service identifier")
	}
}
