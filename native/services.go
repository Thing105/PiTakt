package main

import (
	"context"
	"time"

	"github.com/godbus/dbus/v5"
)

const systemd = "org.freedesktop.systemd1"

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
	manager := s.conn.Object(systemd, "/org/freedesktop/systemd1")
	for _, name := range units {
		var path dbus.ObjectPath
		err := manager.CallWithContext(ctx, systemd+".Manager.GetUnit", 0, name).Store(&path)
		if err != nil {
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
