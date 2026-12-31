package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const systemd = "org.freedesktop.systemd1"
const managerPath = "/org/freedesktop/systemd1"
const userServicePrefix = "user:"

type serviceReader struct {
	system *dbus.Conn
	user   *dbus.Conn
}

func (s *serviceReader) close() {
	for _, conn := range []*dbus.Conn{s.system, s.user} {
		if conn != nil {
			_ = conn.Close()
		}
	}
	s.system, s.user = nil, nil
}

func connectManager(user bool) (*dbus.Conn, error) {
	if user {
		return dbus.Connect("unix:path=/run/user/" + strconv.Itoa(os.Getuid()) + "/bus")
	}
	return dbus.ConnectSystemBus()
}

func (s *serviceReader) manager(user bool) *dbus.Conn {
	slot := &s.system
	if user {
		slot = &s.user
	}
	if *slot != nil {
		if (*slot).Connected() {
			return *slot
		}
		_ = (*slot).Close()
	}
	*slot, _ = connectManager(user)
	return *slot
}

func validWatchedUnit(unit string) bool {
	name, _ := strings.CutPrefix(unit, userServicePrefix)
	return unitPattern.MatchString(name) && !strings.HasPrefix(name, userServicePrefix)
}

func (s *serviceReader) states(units []string) (map[string]string, map[string]string) {
	status := make(map[string]string, len(units))
	groups := make(map[string]string, len(units))
	for _, name := range units {
		status[name] = "unknown"
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, key := range units {
		name, user := strings.CutPrefix(key, userServicePrefix)
		conn := s.manager(user)
		if conn == nil {
			continue
		}
		manager := conn.Object(systemd, managerPath)
		var path dbus.ObjectPath
		err := manager.CallWithContext(ctx, systemd+".Manager.GetUnit", 0, name).Store(&path)
		if err != nil {
			var failure dbus.Error
			if errors.As(err, &failure) && failure.Name == systemd+".NoSuchUnit" {
				status[key] = "inactive"
			}
			continue
		}
		var result dbus.Variant
		err = conn.Object(systemd, path).CallWithContext(
			ctx, "org.freedesktop.DBus.Properties.Get", 0, systemd+".Unit", "ActiveState",
		).Store(&result)
		if value, ok := result.Value().(string); err == nil && ok {
			status[key] = value
			if value == "active" {
				err := conn.Object(systemd, path).CallWithContext(ctx,
					"org.freedesktop.DBus.Properties.Get", 0, systemd+".Service", "ControlGroup").Store(&result)
				if group, ok := result.Value().(string); err == nil && ok && validGroup(group) {
					groups[key] = group
				}
			}
		}
	}
	return status, groups
}

func validGroup(group string) bool {
	return strings.HasPrefix(group, "/") && group != "/" && filepath.Clean(group) == group
}

func processGroup(pid int) string {
	for _, line := range strings.Split(read("/proc/"+strconv.Itoa(pid)+"/cgroup"), "\n") {
		if group, ok := strings.CutPrefix(line, "0::"); ok && validGroup(group) {
			return group
		}
	}
	return ""
}

func serviceNameInGroup(group string) string {
	if uid, child, user := userManagerGroup(group); user {
		if uid == os.Getuid() {
			for _, part := range strings.Split(child, "/") {
				if unitPattern.MatchString(part) {
					return userServicePrefix + part
				}
			}
		}
		return ""
	}
	for _, part := range strings.Split(group, "/") {
		if unitPattern.MatchString(part) {
			return part
		}
	}
	return ""
}

func userManagerGroup(group string) (int, string, bool) {
	tail, ok := strings.CutPrefix(group, "/user.slice/user-")
	if !ok {
		return 0, "", false
	}
	owner, rest, ok := strings.Cut(tail, ".slice/")
	if !ok {
		return 0, "", false
	}
	uid, err := strconv.Atoi(owner)
	if err != nil || uid < 0 {
		return 0, "", false
	}
	wrapper := "user@" + owner + ".service"
	if rest == wrapper {
		return uid, "", true
	}
	child, ok := strings.CutPrefix(rest, wrapper+"/")
	return uid, child, ok
}

func watchedService(group, canonical string, watched []string, groups map[string]string) string {
	if slices.Contains(watched, canonical) {
		return canonical
	}
	for _, unit := range watched {
		if _, _, user := userManagerGroup(group); user && !strings.HasPrefix(unit, userServicePrefix) {
			continue
		}
		path := groups[unit]
		if path != "" && (group == path || strings.HasPrefix(group, path+"/")) {
			return unit
		}
	}
	return ""
}

func (r taskRow) hasCurrentPID() bool {
	return r.PID > 0 && r.Started != 0 && processStart(uint64(r.PID)) == r.Started
}

func processStart(pid uint64) uint64 {
	stat := read("/proc/" + strconv.FormatUint(pid, 10) + "/stat")
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return 0
	}
	cols := strings.Fields(stat[end+1:])
	if len(cols) <= 19 {
		return 0
	}
	return number(cols[19])
}

func unitForProcess(ctx context.Context, conn *dbus.Conn, pid uint32) (string, error) {
	var path dbus.ObjectPath
	err := conn.Object(systemd, managerPath).CallWithContext(ctx, systemd+".Manager.GetUnitByPID", 0, pid).Store(&path)
	if err != nil {
		var failure dbus.Error
		if errors.As(err, &failure) && strings.HasSuffix(failure.Name, ".NoUnitForPID") {
			return "", nil
		}
		return "", err
	}
	var property dbus.Variant
	err = conn.Object(systemd, path).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, systemd+".Unit", "Id").Store(&property)
	if err != nil {
		return "", err
	}
	name, _ := property.Value().(string)
	if !unitPattern.MatchString(name) {
		return "", nil
	}
	return name, nil
}

func (app *application) serviceForProcess(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	q := r.URL.Query()
	pid, err := strconv.ParseUint(q.Get("pid"), 10, 32)
	start, startErr := strconv.ParseUint(q.Get("start"), 10, 64)
	if err != nil || startErr != nil || pid == 0 || start == 0 {
		reject(w, 400)
		return
	}
	if processStart(pid) != start {
		reject(w, 409)
		return
	}
	if !app.discovery.TryLock() {
		reject(w, 429)
		return
	}
	defer app.discovery.Unlock()
	group := processGroup(int(pid))
	uid, _, user := userManagerGroup(group)
	if user && (uid != os.Getuid() || serviceNameInGroup(group) == "") {
		jsonResponse(w, 200, object{"unit": "", "watched": false})
		return
	}
	conn, err := connectManager(user)
	if err != nil {
		reject(w, 503)
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	name, err := unitForProcess(ctx, conn, uint32(pid))
	if err != nil {
		reject(w, 503)
		return
	}
	if processStart(pid) != start || group != processGroup(int(pid)) {
		reject(w, 409)
		return
	}
	if user && name != "" {
		name = userServicePrefix + name
	} else if strings.HasPrefix(name, "user@") {
		name = ""
	}
	var groups map[string]string
	if current := app.current.Load(); current != nil {
		groups = current.serviceGroups
	}
	watched := watchedService(group, name, app.watchedUnits(), groups)
	if watched != "" {
		name = watched
	}
	jsonResponse(w, 200, object{"unit": name, "watched": watched != ""})
}
