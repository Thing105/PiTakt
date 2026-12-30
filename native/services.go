package main

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const systemd = "org.freedesktop.systemd1"
const managerPath = "/org/freedesktop/systemd1"

type serviceReader struct {
	conn *dbus.Conn
}

func (s *serviceReader) close() {
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

func (s *serviceReader) states(units []string) map[string]string {
	status := make(map[string]string, len(units))
	for _, name := range units {
		status[name] = "unknown"
	}
	if len(units) == 0 {
		return status
	}
	if s.conn == nil || !s.conn.Connected() {
		s.close()
		conn, err := dbus.ConnectSystemBus()
		if err != nil {
			return status
		}
		s.conn = conn
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	manager := s.conn.Object(systemd, managerPath)
	for _, name := range units {
		var path dbus.ObjectPath
		err := manager.CallWithContext(ctx, systemd+".Manager.GetUnit", 0, name).Store(&path)
		if err != nil {
			var failure dbus.Error
			if errors.As(err, &failure) && failure.Name == systemd+".NoSuchUnit" {
				status[name] = "inactive"
			}
			continue
		}
		var result dbus.Variant
		err = s.conn.Object(systemd, path).CallWithContext(
			ctx, "org.freedesktop.DBus.Properties.Get", 0, systemd+".Unit", "ActiveState",
		).Store(&result)
		if value, ok := result.Value().(string); err == nil && ok {
			status[name] = value
		}
	}
	return status
}

type unitStatus struct {
	Name, Description, LoadState, ActiveState, SubState, Following string
	Path                                                           dbus.ObjectPath
	JobID                                                          uint32
	JobType                                                        string
	JobPath                                                        dbus.ObjectPath
}

func activeUnits(ctx context.Context, conn *dbus.Conn) ([]string, error) {
	var units []unitStatus
	err := conn.Object(systemd, managerPath).CallWithContext(ctx, systemd+".Manager.ListUnitsFiltered", 0, []string{"active"}).Store(&units)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, min(256, len(units)))
	for _, unit := range units {
		if unit.SubState == "running" && unitPattern.MatchString(unit.Name) {
			names = append(names, unit.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (app *application) availableServices(w http.ResponseWriter, r *http.Request) {
	if !app.authorize(w, r) {
		return
	}
	if !app.discovery.TryLock() {
		reject(w, 429)
		return
	}
	defer app.discovery.Unlock()
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		reject(w, 503)
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	names, err := activeUnits(ctx, conn)
	if err != nil {
		reject(w, 503)
		return
	}
	jsonResponse(w, 200, object{"units": names})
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
	conn, err := dbus.ConnectSystemBus()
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
	if processStart(pid) != start {
		reject(w, 409)
		return
	}
	jsonResponse(w, 200, object{"unit": name})
}
