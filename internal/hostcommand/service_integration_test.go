package hostcommand_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Ad-Quanta/alcor-device-farm/internal/database"
	"github.com/Ad-Quanta/alcor-device-farm/internal/domain"
	"github.com/Ad-Quanta/alcor-device-farm/internal/hostcommand"
)

func TestHeartbeatBringsOfflineHostOnline(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-1", "pending-container-1", nil, nil, "provisioning", "unknown")
	service := hostcommand.New(db)
	result, err := service.Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"cpu": 8, "device_slots": 2},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-1", Serial: "emulator-5554", LifecycleStatus: "ready", HealthStatus: "healthy",
			Connection: map[string]any{"adb_endpoint": "10.0.0.8:31000", "appium_endpoint": "http://10.0.0.8:4723", "appium_udid": "emulator-5554"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "online" || result.Devices != 1 || result.ReceivedAt.IsZero() {
		t.Fatalf("heartbeat result=%+v", result)
	}
	var status, lifecycle, health, serial string
	var adbEndpoint, appiumEndpoint *string
	var heartbeat *time.Time
	if err := db.Pool().QueryRow(context.Background(), "SELECT status,last_heartbeat_at FROM device_hosts WHERE id=$1", result.HostID).Scan(&status, &heartbeat); err != nil {
		t.Fatal(err)
	}
	if status != "online" || heartbeat == nil {
		t.Fatalf("host status=%s heartbeat=%v", status, heartbeat)
	}
	var lastSeen *time.Time
	var appiumUDID string
	if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,serial,adb_endpoint,appium_endpoint,
		COALESCE(capabilities->>'appiumUdid',''),last_seen_at FROM devices WHERE id='device_0000000000001'`).
		Scan(&lifecycle, &health, &serial, &adbEndpoint, &appiumEndpoint, &appiumUDID, &lastSeen); err != nil {
		t.Fatal(err)
	}
	if lifecycle != "ready" || health != "healthy" || serial != "emulator-5554" || adbEndpoint == nil || *adbEndpoint != "10.0.0.8:31000" ||
		appiumEndpoint == nil || *appiumEndpoint != "http://10.0.0.8:4723" || appiumUDID != "emulator-5554" || lastSeen == nil {
		t.Fatalf("device lifecycle=%s health=%s serial=%s adb=%v appium=%v appium_udid=%s last_seen=%v", lifecycle, health, serial, adbEndpoint, appiumEndpoint, appiumUDID, lastSeen)
	}
}

func TestHeartbeatRewritesHostAddressNameAndPool(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	if _, err := db.Pool().Exec(context.Background(), `UPDATE device_hosts SET name='安卓宿主机 - 10.0.30.171', address='10.0.30.171' WHERE id='host_000000000000001'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(context.Background(), `INSERT INTO device_pools
		(id,name,platform,default_lease_seconds,max_lease_seconds,max_concurrency,status)
		VALUES ('pool_000000000000001','android-10.0.30.171','android',300,3600,1,'active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
		Environment: map[string]any{"address": "10.0.30.7"},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-1", Serial: "10.0.30.7:32769",
			LifecycleStatus: "stopped", HealthStatus: "unknown"}},
	}); err != nil {
		t.Fatal(err)
	}
	var hostName, hostAddress, poolName string
	if err := db.Pool().QueryRow(context.Background(), `SELECT name,COALESCE(address,'') FROM device_hosts WHERE id='host_000000000000001'`).
		Scan(&hostName, &hostAddress); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool().QueryRow(context.Background(), `SELECT name FROM device_pools WHERE id='pool_000000000000001'`).Scan(&poolName); err != nil {
		t.Fatal(err)
	}
	if hostName != "安卓宿主机 - 10.0.30.7" || hostAddress != "10.0.30.7" || poolName != "android-10.0.30.7" {
		t.Fatalf("host=%s address=%s pool=%s", hostName, hostAddress, poolName)
	}
}

func TestHeartbeatDoesNotMaskSTFUnhealthyState(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-1", "emulator-5554",
		nil, nil, "ready", "unhealthy")
	if _, err := db.Pool().Exec(context.Background(), `UPDATE devices SET
		health_reason='device is not visible through STF',consecutive_failures=2
		WHERE id='device_0000000000001'`); err != nil {
		t.Fatal(err)
	}
	_, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-1", Serial: "emulator-5554",
			LifecycleStatus: "ready", HealthStatus: "healthy", Connection: map[string]any{
				"adb_endpoint": "10.0.0.8:31000", "appium_endpoint": "http://10.0.0.8:4723", "appium_udid": "emulator-5554"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var health, reason string
	var failures int
	if err := db.Pool().QueryRow(context.Background(), `SELECT health_status,health_reason,consecutive_failures
		FROM devices WHERE id='device_0000000000001'`).Scan(&health, &reason, &failures); err != nil {
		t.Fatal(err)
	}
	if health != "unhealthy" || reason != "device is not visible through STF" || failures != 2 {
		t.Fatalf("health=%s reason=%q failures=%d", health, reason, failures)
	}
}

func TestHeartbeatRestoresActiveAssignmentOnlyAfterTransientHostOutage(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-1", "emulator-5554",
		nil, nil, "quarantined", "degraded")
	if _, err := db.Pool().Exec(context.Background(), `UPDATE devices SET health_reason=$1 WHERE id='device_0000000000001'`, domain.HostUnavailableReason); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(context.Background(), `INSERT INTO device_pools(id,name,default_lease_seconds,max_lease_seconds,max_concurrency,status)
		VALUES('pool_000000000000001','recovery-pool',600,3600,1,'active');
		INSERT INTO device_pool_devices(pool_id,device_id,enabled)
		VALUES('pool_000000000000001','device_0000000000001',true);
		INSERT INTO device_reservations(id,client_id,pool_id,device_id,owner_type,owner_id,lease_seconds,status,idempotency_key,starts_at,expires_at)
		VALUES('reservation_00000001','console','pool_000000000000001','device_0000000000001','manual','remote-owner',600,'active','host-recovery-reservation',clock_timestamp(),clock_timestamp()+interval '10 minutes');
		INSERT INTO device_sessions(id,reservation_id,device_id,status,started_at,connection_metadata)
		VALUES('session_000000000001','reservation_00000001','device_0000000000001','active',clock_timestamp(),'{}')`); err != nil {
		t.Fatal(err)
	}
	_, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-1", Serial: "emulator-5554",
			LifecycleStatus: "ready", HealthStatus: "healthy", Connection: map[string]any{
				"adb_endpoint": "10.0.0.8:31000", "appium_endpoint": "http://10.0.0.8:4723", "appium_udid": "emulator-5554"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var lifecycle, health string
	var reason *string
	if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,health_reason
		FROM devices WHERE id='device_0000000000001'`).Scan(&lifecycle, &health, &reason); err != nil {
		t.Fatal(err)
	}
	if lifecycle != "busy" || health != "healthy" || reason != nil {
		t.Fatalf("lifecycle=%s health=%s reason=%v", lifecycle, health, reason)
	}
}

func TestHeartbeatDoesNotRecoverManualOrDependencyQuarantine(t *testing.T) {
	db := openTestDatabase(t)
	for _, reason := range []string{"manual maintenance", "device is not visible through STF", "Appium health check failed"} {
		seedHost(t, db)
		seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-1", "emulator-5554",
			nil, nil, "quarantined", "degraded")
		if _, err := db.Pool().Exec(context.Background(), `UPDATE devices SET health_reason=$1 WHERE id='device_0000000000001'`, reason); err != nil {
			t.Fatal(err)
		}
		_, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
			AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
			Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-1", Serial: "emulator-5554",
				LifecycleStatus: "ready", HealthStatus: "healthy", Connection: map[string]any{
					"adb_endpoint": "10.0.0.8:31000", "appium_endpoint": "http://10.0.0.8:4723", "appium_udid": "emulator-5554"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var lifecycle, health, storedReason string
		if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,health_reason
			FROM devices WHERE id='device_0000000000001'`).Scan(&lifecycle, &health, &storedReason); err != nil {
			t.Fatal(err)
		}
		if lifecycle != "quarantined" || health != "degraded" || storedReason != reason {
			t.Fatalf("reason=%q lifecycle=%s health=%s stored=%q", reason, lifecycle, health, storedReason)
		}
	}
}

func TestStoppedHeartbeatMayOmitConnectionAndPreservesLastKnownEndpoints(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	adbEndpoint, appiumEndpoint := "10.0.0.8:31000", "http://10.0.0.8:4723"
	seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-1", "emulator-5554",
		&adbEndpoint, &appiumEndpoint, "ready", "healthy")
	result, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-1", LifecycleStatus: "stopped", HealthStatus: "unknown",
			Connection: map[string]any{"adb_endpoint": "", "appium_endpoint": "", "appium_udid": ""}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "online" || result.Devices != 1 {
		t.Fatalf("heartbeat result=%+v", result)
	}
	var lifecycle, health, serial string
	var actualADB, actualAppium *string
	var lastSeen *time.Time
	if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,serial,
		adb_endpoint,appium_endpoint,last_seen_at FROM devices WHERE id='device_0000000000001'`).Scan(
		&lifecycle, &health, &serial, &actualADB, &actualAppium, &lastSeen); err != nil {
		t.Fatal(err)
	}
	if lifecycle != "stopped" || health != "unknown" || serial != "emulator-5554" ||
		actualADB == nil || *actualADB != adbEndpoint || actualAppium == nil || *actualAppium != appiumEndpoint || lastSeen == nil {
		t.Fatalf("lifecycle=%s health=%s serial=%s adb=%v appium=%v last_seen=%v",
			lifecycle, health, serial, actualADB, actualAppium, lastSeen)
	}
}

func TestHeartbeatPreservesProvisioningStateDuringInFlightRebuild(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-1", "old-serial",
		nil, nil, "provisioning", "unknown")
	if _, err := db.Pool().Exec(context.Background(), `INSERT INTO device_host_commands
		(id,host_id,command_type,payload,status,max_attempts,idempotency_key)
		VALUES('command_000000000001','host_000000000000001','rebuild',
		'{"device_id":"device_0000000000001","provider_ref":"container-1"}','pending',3,'heartbeat-rebuild-in-flight')`); err != nil {
		t.Fatal(err)
	}
	_, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-1", Serial: "new-serial",
			LifecycleStatus: "ready", HealthStatus: "healthy", Connection: map[string]any{
				"adb_endpoint": "10.0.0.8:31000", "appium_endpoint": "http://10.0.0.8:4723", "appium_udid": "emulator-5554"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var lifecycle, health, serial string
	var lastSeen *time.Time
	if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,serial,last_seen_at
		FROM devices WHERE id='device_0000000000001'`).Scan(&lifecycle, &health, &serial, &lastSeen); err != nil {
		t.Fatal(err)
	}
	if lifecycle != "provisioning" || health != "unknown" || serial != "new-serial" || lastSeen == nil {
		t.Fatalf("lifecycle=%s health=%s serial=%s last_seen=%v", lifecycle, health, serial, lastSeen)
	}
}

func TestHeartbeatPreservesProvisioningStateDuringRuntimeProfileUpdate(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-1", "old-serial",
		nil, nil, "provisioning", "unknown")
	if _, err := db.Pool().Exec(context.Background(), `INSERT INTO device_host_commands
		(id,host_id,command_type,payload,status,max_attempts,idempotency_key)
		VALUES('command_000000000002','host_000000000000001','restart',
		'{"device_id":"device_0000000000001","provider_ref":"container-1","operation_kind":"runtime_profile_update"}','pending',1,'heartbeat-runtime-profile-in-flight')`); err != nil {
		t.Fatal(err)
	}
	_, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-1", Serial: "new-serial",
			LifecycleStatus: "ready", HealthStatus: "healthy", Connection: map[string]any{
				"adb_endpoint": "10.0.0.8:31000", "appium_endpoint": "http://10.0.0.8:4723", "appium_udid": "emulator-5554"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var lifecycle, health, serial string
	var lastSeen *time.Time
	if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,serial,last_seen_at
		FROM devices WHERE id='device_0000000000001'`).Scan(&lifecycle, &health, &serial, &lastSeen); err != nil {
		t.Fatal(err)
	}
	if lifecycle != "provisioning" || health != "unknown" || serial != "new-serial" || lastSeen == nil {
		t.Fatalf("lifecycle=%s health=%s serial=%s last_seen=%v", lifecycle, health, serial, lastSeen)
	}
}

func TestHeartbeatMayReuseConnectionIdentityFromQuarantinedPoolExitRecord(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-active", "old-active-serial",
		nil, nil, "booting", "unknown")
	staleADB, staleAppium := "10.0.0.8:31000", "http://10.0.0.8:4723"
	seedDevice(t, db, "device_0000000000002", "host_000000000000001", "container-retired", "reused-serial",
		&staleADB, &staleAppium, "quarantined", "unhealthy")
	_, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-active", Serial: "reused-serial",
			LifecycleStatus: "ready", HealthStatus: "healthy", Connection: map[string]any{
				"adb_endpoint": staleADB, "appium_endpoint": staleAppium, "appium_udid": "emulator-5554"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var lifecycle, health, serial string
	if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,serial
		FROM devices WHERE id='device_0000000000001'`).Scan(&lifecycle, &health, &serial); err != nil {
		t.Fatal(err)
	}
	if lifecycle != "ready" || health != "healthy" || serial != "reused-serial" {
		t.Fatalf("lifecycle=%s health=%s serial=%s", lifecycle, health, serial)
	}
	var count int
	if err := db.Pool().QueryRow(context.Background(), `SELECT count(*) FROM devices WHERE serial='reused-serial'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("devices sharing retired connection identity=%d", count)
	}
}

func TestHeartbeatDoesNotCreateOrCrossBindDiscoveredDevice(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	if _, err := db.Pool().Exec(context.Background(), `INSERT INTO device_hosts
        (id,name,host_type,status) VALUES ('host_000000000000002','other-command-host','docker_emulator','offline')`); err != nil {
		t.Fatal(err)
	}
	seedDevice(t, db, "device_0000000000002", "host_000000000000002", "container-other", "other-serial", nil, nil, "provisioning", "unknown")
	service := hostcommand.New(db)
	_, err := service.Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 2},
		Devices: []hostcommand.DiscoveredDevice{
			{ProviderRef: "container-unregistered", Serial: "unregistered-serial", LifecycleStatus: "booting", HealthStatus: "unknown"},
			{ProviderRef: "container-other", Serial: "forged-cross-host-serial", LifecycleStatus: "ready", HealthStatus: "healthy"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.Pool().QueryRow(context.Background(), "SELECT count(*) FROM devices").Scan(&count); err != nil {
		t.Fatal(err)
	}
	var serial string
	if err := db.Pool().QueryRow(context.Background(), "SELECT serial FROM devices WHERE id='device_0000000000002'").Scan(&serial); err != nil {
		t.Fatal(err)
	}
	if count != 1 || serial != "other-serial" {
		t.Fatalf("device count=%d cross-host serial=%s", count, serial)
	}
}

func TestIOSHeartbeatReadinessControlsHostAndPersistsOnlyRegisteredInventory(t *testing.T) {
	db := openTestDatabase(t)
	seedIOSHost(t, db)
	if _, err := db.Pool().Exec(context.Background(), `
		INSERT INTO devices(id,host_id,platform,device_kind,provider_type,provider_ref,lifecycle_mode,serial,appium_endpoint,capabilities,lifecycle_status,health_status)
		VALUES('ios_device_000000001','ios_host_000000000001','ios','simulator','appium_device_farm_ios','SIM-ALLOWED','rebuild','SIM-ALLOWED',
		'http://127.0.0.1:4723','{"platformName":"iOS"}','stopped','unknown')`); err != nil {
		t.Fatal(err)
	}
	service := hostcommand.New(db)
	input := hostcommand.HeartbeatInput{AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 2},
		Environment: map[string]any{"host_os": "macos", "host_arch": "arm64", "host_readiness": map[string]any{"ready": false,
			"reasons": []any{"appium_node_not_ready"}}},
		Devices: []hostcommand.DiscoveredDevice{
			{ProviderRef: "SIM-ALLOWED", Serial: "SIM-ALLOWED", Platform: "ios", DeviceKind: "simulator", ProviderType: "appium_device_farm_ios",
				LifecycleStatus: "booting", HealthStatus: "degraded", Connection: map[string]any{"appium_endpoint": "http://127.0.0.1:4723", "appium_udid": "SIM-ALLOWED"},
				Capabilities: map[string]any{"platformName": "iOS", "platformVersion": "26.3", "providerBusy": true, "allowlisted": true},
				Components:   map[string]string{"transport": "passed", "os_ready": "passed", "automation": "passed", "router": "failed", "remote_control": "unsupported"}},
			{ProviderRef: "SIM-UNKNOWN", Serial: "SIM-UNKNOWN", Platform: "ios", DeviceKind: "simulator", ProviderType: "appium_device_farm_ios",
				LifecycleStatus: "stopped", HealthStatus: "unknown"},
		}}
	result, err := service.Heartbeat(context.Background(), "ios_host_000000000001", input)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "maintenance" {
		t.Fatalf("status=%s", result.Status)
	}
	var status, hostOS, hostArch, lifecycle, health, platformVersion, router string
	var providerBusy, autoMaintenance bool
	var readinessFailureStartedAt *time.Time
	var usedCPU float64
	var usedSlots int
	if err := db.Pool().QueryRow(context.Background(), `SELECT status,host_os,host_arch,COALESCE((used_capacity->>'cpu_cores')::float,0),
		COALESCE((used_capacity->>'device_slots')::int,0),COALESCE((capabilities->>'host_readiness_auto_maintenance')::boolean,false),
		NULLIF(capabilities->>'host_readiness_failure_started_at','')::timestamptz
		FROM device_hosts WHERE id='ios_host_000000000001'`).Scan(&status, &hostOS, &hostArch, &usedCPU, &usedSlots,
		&autoMaintenance, &readinessFailureStartedAt); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,capabilities->>'platformVersion',
		(capabilities->>'providerBusy')::boolean,capabilities->'componentHealth'->>'router' FROM devices WHERE id='ios_device_000000001'`).
		Scan(&lifecycle, &health, &platformVersion, &providerBusy, &router); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.Pool().QueryRow(context.Background(), `SELECT count(*) FROM devices WHERE provider_ref='SIM-UNKNOWN'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if status != "maintenance" || !autoMaintenance || readinessFailureStartedAt == nil || hostOS != "macos" || hostArch != "arm64" || usedCPU != 0 || usedSlots != 1 || lifecycle != "booting" ||
		health != "degraded" || platformVersion != "26.3" || !providerBusy || router != "failed" || count != 0 {
		t.Fatalf("host=%s/%s/%s cpu=%v slots=%d device=%s/%s version=%s busy=%v router=%s unknown=%d", status, hostOS, hostArch,
			usedCPU, usedSlots, lifecycle, health, platformVersion, providerBusy, router, count)
	}
	input.AgentTime = time.Now().UTC()
	input.Environment["host_readiness"] = map[string]any{"ready": true, "reasons": []any{}}
	input.Devices[0].LifecycleStatus, input.Devices[0].HealthStatus = "ready", "healthy"
	input.Devices[0].Capabilities["providerBusy"] = false
	input.Devices[0].Components["router"] = "passed"
	result, err = service.Heartbeat(context.Background(), "ios_host_000000000001", input)
	if err != nil || result.Status != "online" {
		t.Fatalf("recovery result=%+v error=%v", result, err)
	}
	var failureTimestampPresent bool
	if err := db.Pool().QueryRow(context.Background(), `SELECT capabilities ? 'host_readiness_failure_started_at'
		FROM device_hosts WHERE id='ios_host_000000000001'`).Scan(&failureTimestampPresent); err != nil {
		t.Fatal(err)
	}
	if failureTimestampPresent {
		t.Fatal("宿主机就绪恢复后仍保留故障起始时间")
	}
	if _, err := db.Pool().Exec(context.Background(), `UPDATE device_hosts SET status='maintenance' WHERE id='ios_host_000000000001'`); err != nil {
		t.Fatal(err)
	}
	input.AgentTime = time.Now().UTC()
	result, err = service.Heartbeat(context.Background(), "ios_host_000000000001", input)
	if err != nil || result.Status != "maintenance" {
		t.Fatalf("manual maintenance was overridden: result=%+v error=%v", result, err)
	}
	input.AgentTime = time.Now().UTC()
	input.Environment["host_readiness"] = map[string]any{"ready": false, "reasons": []any{"appium_node_not_ready"}}
	if result, err = service.Heartbeat(context.Background(), "ios_host_000000000001", input); err != nil || result.Status != "maintenance" {
		t.Fatalf("manual maintenance changed during readiness failure: result=%+v error=%v", result, err)
	}
	input.AgentTime = time.Now().UTC()
	input.Environment["host_readiness"] = map[string]any{"ready": true, "reasons": []any{}}
	if result, err = service.Heartbeat(context.Background(), "ios_host_000000000001", input); err != nil || result.Status != "maintenance" {
		t.Fatalf("manual maintenance was cleared after readiness recovery: result=%+v error=%v", result, err)
	}
}

func TestIOSHeartbeatSelectsFirstHealthySimulatorAsDefaultPoolTemplate(t *testing.T) {
	db := openTestDatabase(t)
	seedIOSHost(t, db)
	if _, err := db.Pool().Exec(context.Background(), `
		INSERT INTO device_pools(id,name,platform,default_lease_seconds,max_lease_seconds,max_concurrency,total_target,min_ready,status)
		VALUES('ios_pool_000000000001','iOS 默认池','ios',1800,86400,1,1,0,'active');
		INSERT INTO devices(id,host_id,platform,device_kind,provider_type,provider_ref,lifecycle_mode,serial,appium_endpoint,capabilities,lifecycle_status,health_status)
		VALUES('ios_device_000000001','ios_host_000000000001','ios','simulator','appium_device_farm_ios','SIM-DEFAULT','rebuild','SIM-DEFAULT',
		'http://127.0.0.1:4723','{"platformName":"iOS","runtimeId":"runtime-ios-26","deviceTypeId":"iphone-17"}','booting','degraded');
		INSERT INTO device_pool_devices(pool_id,device_id,enabled)
		VALUES('ios_pool_000000000001','ios_device_000000001',true)`); err != nil {
		t.Fatal(err)
	}

	_, err := hostcommand.New(db).Heartbeat(context.Background(), "ios_host_000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(),
		Capacity:  map[string]any{"device_slots": 2},
		Environment: map[string]any{
			"host_os": "macos", "host_arch": "arm64", "host_readiness": map[string]any{"ready": true, "reasons": []any{}},
		},
		Devices: []hostcommand.DiscoveredDevice{{
			ProviderRef: "SIM-DEFAULT", Serial: "SIM-DEFAULT", Platform: "ios", DeviceKind: "simulator", ProviderType: "appium_device_farm_ios",
			LifecycleStatus: "ready", HealthStatus: "healthy",
			Connection:   map[string]any{"appium_endpoint": "http://127.0.0.1:4723", "appium_udid": "SIM-DEFAULT"},
			Capabilities: map[string]any{"platformName": "iOS", "runtimeId": "runtime-ios-26", "deviceTypeId": "iphone-17", "allowlisted": true},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	var baseDeviceID *string
	if err := db.Pool().QueryRow(context.Background(), `SELECT base_device_id FROM device_pools WHERE id='ios_pool_000000000001'`).Scan(&baseDeviceID); err != nil {
		t.Fatal(err)
	}
	if baseDeviceID == nil || *baseDeviceID != "ios_device_000000001" {
		t.Fatalf("base_device_id=%v", baseDeviceID)
	}

	if _, err := db.Pool().Exec(context.Background(), `
		INSERT INTO devices(id,host_id,platform,device_kind,provider_type,provider_ref,lifecycle_mode,serial,appium_endpoint,capabilities,lifecycle_status,health_status)
		VALUES('ios_device_000000002','ios_host_000000000001','ios','simulator','appium_device_farm_ios','SIM-SECOND','rebuild','SIM-SECOND',
		'http://127.0.0.1:4723','{"platformName":"iOS","runtimeId":"runtime-ios-26","deviceTypeId":"iphone-17"}','booting','degraded');
		INSERT INTO device_pool_devices(pool_id,device_id,enabled)
		VALUES('ios_pool_000000000001','ios_device_000000002',true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := hostcommand.New(db).Heartbeat(context.Background(), "ios_host_000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 2},
		Environment: map[string]any{"host_os": "macos", "host_arch": "arm64", "host_readiness": map[string]any{"ready": true, "reasons": []any{}}},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "SIM-SECOND", Serial: "SIM-SECOND", Platform: "ios", DeviceKind: "simulator", ProviderType: "appium_device_farm_ios",
			LifecycleStatus: "ready", HealthStatus: "healthy", Connection: map[string]any{"appium_endpoint": "http://127.0.0.1:4723", "appium_udid": "SIM-SECOND"},
			Capabilities: map[string]any{"platformName": "iOS", "runtimeId": "runtime-ios-26", "deviceTypeId": "iphone-17", "allowlisted": true}}},
	}); err != nil {
		t.Fatal(err)
	}
	// A later healthy Simulator never overwrites the established template.
	var preserved *string
	if err := db.Pool().QueryRow(context.Background(), `SELECT base_device_id FROM device_pools WHERE id='ios_pool_000000000001'`).Scan(&preserved); err != nil {
		t.Fatal(err)
	}
	if preserved == nil || *preserved != "ios_device_000000001" {
		t.Fatalf("preserved base_device_id=%v", preserved)
	}
}

func TestIOSHeartbeatRecoversAutomaticSharedAutomationQuarantine(t *testing.T) {
	db := openTestDatabase(t)
	seedIOSHost(t, db)
	if _, err := db.Pool().Exec(context.Background(), `
		INSERT INTO devices(id,host_id,platform,device_kind,provider_type,provider_ref,lifecycle_mode,serial,appium_endpoint,capabilities,lifecycle_status,health_status,health_reason,consecutive_failures)
		VALUES('ios_device_000000001','ios_host_000000000001','ios','simulator','appium_device_farm_ios','SIM-RECOVER','rebuild','SIM-RECOVER',
		'http://127.0.0.1:4723','{"platformName":"iOS"}','quarantined','unhealthy',$1,3)`, domain.AgentReportedUnhealthyReason); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(context.Background(), `
		INSERT INTO device_pools(id,name,platform,default_lease_seconds,max_lease_seconds,max_concurrency,total_target,min_ready,base_device_id,status)
		VALUES('ios_pool_000000000001','iOS 默认池','ios',1800,86400,1,1,0,'ios_device_000000001','active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(context.Background(), `
		INSERT INTO device_pool_devices(pool_id,device_id,enabled)
		VALUES('ios_pool_000000000001','ios_device_000000001',true)`); err != nil {
		t.Fatal(err)
	}

	_, err := hostcommand.New(db).Heartbeat(context.Background(), "ios_host_000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 2},
		Environment: map[string]any{"host_os": "macos", "host_arch": "arm64", "host_readiness": map[string]any{"ready": true}},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "SIM-RECOVER", Serial: "SIM-RECOVER", Platform: "ios", DeviceKind: "simulator",
			ProviderType: "appium_device_farm_ios", LifecycleStatus: "ready", HealthStatus: "healthy",
			Connection:   map[string]any{"appium_endpoint": "http://127.0.0.1:4723", "appium_udid": "SIM-RECOVER"},
			Capabilities: map[string]any{"platformName": "iOS", "allowlisted": true}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var lifecycle, health string
	var failures int
	if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,consecutive_failures
		FROM devices WHERE id='ios_device_000000001'`).Scan(&lifecycle, &health, &failures); err != nil {
		t.Fatal(err)
	}
	if lifecycle != "ready" || health != "healthy" || failures != 0 {
		t.Fatalf("recovered iOS device lifecycle=%s health=%s failures=%d", lifecycle, health, failures)
	}
}

func TestHealthyIOSHeartbeatClearsStaleFailureCounter(t *testing.T) {
	db := openTestDatabase(t)
	seedIOSHost(t, db)
	if _, err := db.Pool().Exec(context.Background(), `
		INSERT INTO devices(id,host_id,platform,device_kind,provider_type,provider_ref,lifecycle_mode,serial,appium_endpoint,capabilities,lifecycle_status,health_status,health_reason,consecutive_failures)
		VALUES('ios_device_000000001','ios_host_000000000001','ios','simulator','appium_device_farm_ios','SIM-HEALTHY','rebuild','SIM-HEALTHY',
		'http://127.0.0.1:4723','{"platformName":"iOS"}','ready','degraded','host is unavailable',1)`); err != nil {
		t.Fatal(err)
	}

	_, err := hostcommand.New(db).Heartbeat(context.Background(), "ios_host_000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 2},
		Environment: map[string]any{"host_os": "macos", "host_arch": "arm64", "host_readiness": map[string]any{"ready": true}},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "SIM-HEALTHY", Serial: "SIM-HEALTHY", Platform: "ios", DeviceKind: "simulator",
			ProviderType: "appium_device_farm_ios", LifecycleStatus: "ready", HealthStatus: "healthy",
			Connection:   map[string]any{"appium_endpoint": "http://127.0.0.1:4723", "appium_udid": "SIM-HEALTHY"},
			Capabilities: map[string]any{"platformName": "iOS", "allowlisted": true}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var lifecycle, health string
	var reason *string
	var failures int
	if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,health_reason,consecutive_failures
		FROM devices WHERE id='ios_device_000000001'`).Scan(&lifecycle, &health, &reason, &failures); err != nil {
		t.Fatal(err)
	}
	if lifecycle != "ready" || health != "healthy" || reason != nil || failures != 0 {
		t.Fatalf("healthy heartbeat lifecycle=%s health=%s reason=%v failures=%d", lifecycle, health, reason, failures)
	}
}

func TestIOSHeartbeatRejectsRegisteredIdentityMismatch(t *testing.T) {
	db := openTestDatabase(t)
	seedIOSHost(t, db)
	if _, err := db.Pool().Exec(context.Background(), `
		INSERT INTO devices(id,host_id,platform,device_kind,provider_type,provider_ref,lifecycle_mode,serial,capabilities,lifecycle_status,health_status)
		VALUES('ios_device_000000001','ios_host_000000000001','ios','simulator','appium_device_farm_ios','SIM-1','rebuild','SIM-1','{"platformName":"iOS"}','stopped','unknown')`); err != nil {
		t.Fatal(err)
	}
	_, err := hostcommand.New(db).Heartbeat(context.Background(), "ios_host_000000000001", hostcommand.HeartbeatInput{
		AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
		Environment: map[string]any{"host_os": "macos", "host_arch": "arm64", "host_readiness": map[string]any{"ready": true}},
		Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "SIM-1", Serial: "SIM-1", Platform: "android", DeviceKind: "simulator",
			ProviderType: "appium_device_farm_ios", LifecycleStatus: "ready", HealthStatus: "healthy"}},
	})
	if !errors.Is(err, hostcommand.ErrDeviceIdentityConflict) {
		t.Fatalf("error=%v", err)
	}
}

func TestHeartbeatPreservesReservationAndTerminalLifecycleTruth(t *testing.T) {
	for _, lifecycle := range []string{"reserved", "busy", "recycling", "quarantined", "deleted"} {
		t.Run(lifecycle, func(t *testing.T) {
			db := openTestDatabase(t)
			seedHost(t, db)
			seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-1", "old-serial", nil, nil, lifecycle, "unknown")
			if lifecycle == "quarantined" || lifecycle == "deleted" {
				if _, err := db.Pool().Exec(context.Background(), `UPDATE devices SET health_reason='manual state must be preserved'
                    WHERE id='device_0000000000001'`); err != nil {
					t.Fatal(err)
				}
			}
			incomingLifecycle, incomingHealth := "stopped", "unknown"
			if lifecycle == "quarantined" || lifecycle == "deleted" {
				incomingLifecycle, incomingHealth = "ready", "healthy"
			}
			_, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
				AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 1},
				Devices: []hostcommand.DiscoveredDevice{{ProviderRef: "container-1", Serial: "new-serial", LifecycleStatus: incomingLifecycle,
					HealthStatus: incomingHealth, Connection: map[string]any{"adb_endpoint": "10.0.0.8:32000"}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var actualLifecycle, actualHealth, serial string
			var adbEndpoint, healthReason *string
			var lastSeen *time.Time
			if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,serial,adb_endpoint,health_reason,last_seen_at
                    FROM devices WHERE id='device_0000000000001'`).Scan(&actualLifecycle, &actualHealth, &serial, &adbEndpoint, &healthReason, &lastSeen); err != nil {
				t.Fatal(err)
			}
			if actualLifecycle != lifecycle || actualHealth != "unknown" || serial != "new-serial" || adbEndpoint == nil || lastSeen == nil {
				t.Fatalf("lifecycle=%s health=%s serial=%s adb=%v last_seen=%v", actualLifecycle, actualHealth, serial, adbEndpoint, lastSeen)
			}
			if (lifecycle == "quarantined" || lifecycle == "deleted") && (healthReason == nil || *healthReason != "manual state must be preserved") {
				t.Fatalf("health reason=%v", healthReason)
			}
		})
	}
}

func TestHeartbeatIdentityConflictsRollbackEntireTransaction(t *testing.T) {
	for _, field := range []string{"serial", "adb_endpoint", "appium_endpoint"} {
		t.Run(field, func(t *testing.T) {
			db := openTestDatabase(t)
			seedHost(t, db)
			firstADB, firstAppium := "10.0.0.8:31000", "http://10.0.0.8:4723"
			secondADB, secondAppium := "10.0.0.8:31001", "http://10.0.0.8:4724"
			seedDevice(t, db, "device_0000000000001", "host_000000000000001", "container-1", "serial-1", &firstADB, &firstAppium, "booting", "unknown")
			seedDevice(t, db, "device_0000000000002", "host_000000000000001", "container-2", "serial-2", &secondADB, &secondAppium, "ready", "healthy")
			discovered := hostcommand.DiscoveredDevice{ProviderRef: "container-1", Serial: "new-serial", LifecycleStatus: "ready", HealthStatus: "healthy",
				Connection: map[string]any{"adb_endpoint": "10.0.0.8:32000", "appium_endpoint": "http://10.0.0.8:4823"}}
			switch field {
			case "serial":
				discovered.Serial = "serial-2"
			case "adb_endpoint":
				discovered.Connection["adb_endpoint"] = secondADB
			case "appium_endpoint":
				discovered.Connection["appium_endpoint"] = secondAppium
			}
			_, err := hostcommand.New(db).Heartbeat(context.Background(), "host_000000000000001", hostcommand.HeartbeatInput{
				AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 2}, Devices: []hostcommand.DiscoveredDevice{discovered},
			})
			if !errors.Is(err, hostcommand.ErrDeviceIdentityConflict) {
				t.Fatalf("heartbeat error=%v", err)
			}
			var hostStatus, lifecycle, health, serial string
			if err := db.Pool().QueryRow(context.Background(), "SELECT status FROM device_hosts WHERE id='host_000000000000001'").Scan(&hostStatus); err != nil {
				t.Fatal(err)
			}
			if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status,serial FROM devices
                    WHERE id='device_0000000000001'`).Scan(&lifecycle, &health, &serial); err != nil {
				t.Fatal(err)
			}
			if hostStatus != "offline" || lifecycle != "booting" || health != "unknown" || serial != "serial-1" {
				t.Fatalf("host=%s lifecycle=%s health=%s serial=%s", hostStatus, lifecycle, health, serial)
			}
		})
	}
}

func TestConcurrentClaimsLeaseOneCommandOnce(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	service := hostcommand.New(db)
	if _, err := service.Create(context.Background(), "host_000000000000001", "inspect", map[string]any{"device_id": "device_0000000000001"}, 3, "claim-once-key"); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan []hostcommand.Command, 2)
	errorsChannel := make(chan error, 2)
	for index := 0; index < 2; index++ {
		go func() {
			<-start
			values, err := service.Claim(context.Background(), "host_000000000000001", hostcommand.ClaimInput{LeaseSeconds: 30, MaxCommands: 1})
			if err != nil {
				errorsChannel <- err
				return
			}
			results <- values
		}()
	}
	close(start)
	claimed := 0
	for index := 0; index < 2; index++ {
		select {
		case err := <-errorsChannel:
			t.Fatal(err)
		case values := <-results:
			claimed += len(values)
		}
	}
	if claimed != 1 {
		t.Fatalf("claimed commands=%d", claimed)
	}
}

func TestExpiredLeaseReclaimsAndRejectsOldCompletion(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	service := hostcommand.New(db)
	created, err := service.Create(context.Background(), "host_000000000000001", "restart", map[string]any{"device_id": "device_0000000000001"}, 2, "lease-retry-key")
	if err != nil {
		t.Fatal(err)
	}
	first := claimOne(t, service)
	if _, err := db.Pool().Exec(context.Background(), "UPDATE device_host_commands SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1", created.ID); err != nil {
		t.Fatal(err)
	}
	recovered, err := service.RecoverExpiredOnce(context.Background())
	if err != nil || recovered.Status != "pending" {
		t.Fatalf("recovered=%+v err=%v", recovered, err)
	}
	second := claimOne(t, service)
	if second.Attempt != 2 || first.LeaseToken == nil || second.LeaseToken == nil || *first.LeaseToken == *second.LeaseToken {
		t.Fatalf("first=%+v second=%+v", first, second)
	}
	if _, err := service.Complete(context.Background(), created.ID, hostcommand.CompletionInput{
		LeaseToken: *first.LeaseToken, Attempt: first.Attempt, Status: "succeeded",
	}); !errors.Is(err, hostcommand.ErrConflict) {
		t.Fatalf("old completion error=%v", err)
	}
	completed, err := service.Complete(context.Background(), created.ID, hostcommand.CompletionInput{
		LeaseToken: *second.LeaseToken, Attempt: second.Attempt, Status: "succeeded", Result: map[string]any{"ok": true},
	})
	if err != nil || completed.Status != "succeeded" || completed.CompletedAt == nil {
		t.Fatalf("completed=%+v err=%v", completed, err)
	}
}

func TestExpiredFinalAttemptTimesOut(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	service := hostcommand.New(db)
	created, err := service.Create(context.Background(), "host_000000000000001", "delete", map[string]any{"provider_ref": "container-1"}, 1, "final-attempt-key")
	if err != nil {
		t.Fatal(err)
	}
	claimOne(t, service)
	if _, err := db.Pool().Exec(context.Background(), "UPDATE device_host_commands SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1", created.ID); err != nil {
		t.Fatal(err)
	}
	recovered, err := service.RecoverExpiredOnce(context.Background())
	if err != nil || recovered.Status != "timed_out" || recovered.ErrorCode == nil || recovered.CompletedAt == nil {
		t.Fatalf("recovered=%+v err=%v", recovered, err)
	}
	values, err := service.Claim(context.Background(), "host_000000000000001", hostcommand.ClaimInput{LeaseSeconds: 30, MaxCommands: 1})
	if err != nil || len(values) != 0 {
		t.Fatalf("claim after timeout values=%v err=%v", values, err)
	}
}

func TestRetryableCompletionReturnsCommandToPendingUntilSuccess(t *testing.T) {
	db := openTestDatabase(t)
	seedHost(t, db)
	service := hostcommand.New(db)
	created, err := service.Create(context.Background(), "host_000000000000001", "delete",
		map[string]any{"provider_ref": "container-1"}, 2, "reported-retry-key")
	if err != nil {
		t.Fatal(err)
	}
	first := claimOne(t, service)
	retried, err := service.Complete(context.Background(), created.ID, hostcommand.CompletionInput{
		LeaseToken: *first.LeaseToken, Attempt: first.Attempt, Status: "failed",
		Error: &hostcommand.CompletionError{Code: "EMULATOR_DELETE_FAILED", Message: "temporary cleanup failure", Retryable: true},
	})
	if err != nil || retried.Status != "pending" || retried.CompletedAt != nil || retried.ErrorCode == nil {
		t.Fatalf("retried=%+v err=%v", retried, err)
	}
	second := claimOne(t, service)
	if second.Attempt != 2 {
		t.Fatalf("second attempt=%d", second.Attempt)
	}
	completed, err := service.Complete(context.Background(), created.ID, hostcommand.CompletionInput{
		LeaseToken: *second.LeaseToken, Attempt: second.Attempt, Status: "succeeded", Result: map[string]any{"deleted": true},
	})
	if err != nil || completed.Status != "succeeded" || completed.CompletedAt == nil || completed.ErrorCode != nil {
		t.Fatalf("completed=%+v err=%v", completed, err)
	}
}

func claimOne(t *testing.T, service *hostcommand.Service) hostcommand.Command {
	t.Helper()
	values, err := service.Claim(context.Background(), "host_000000000000001", hostcommand.ClaimInput{LeaseSeconds: 30, MaxCommands: 1})
	if err != nil || len(values) != 1 {
		t.Fatalf("claim values=%v err=%v", values, err)
	}
	return values[0]
}

func TestHeartbeatOnlyQuarantinesMissingIOSDeviceAfterCompleteInventory(t *testing.T) {
	db := openTestDatabase(t)
	seedIOSHost(t, db)
	if _, err := db.Pool().Exec(context.Background(), `INSERT INTO devices
		(id,host_id,platform,device_kind,provider_type,provider_ref,lifecycle_mode,serial,capabilities,
		 lifecycle_status,health_status,last_seen_at)
		VALUES('ios_device_0000000001','ios_host_000000000001','ios','simulator','appium_device_farm_ios',
		'00000000-0000-0000-0000-000000000001','rebuild','00000000-0000-0000-0000-000000000001','{}',
		'ready','healthy',clock_timestamp()-interval '1 minute')`); err != nil {
		t.Fatal(err)
	}
	service := hostcommand.New(db)
	for _, complete := range []bool{false, true} {
		_, err := service.Heartbeat(context.Background(), "ios_host_000000000001", hostcommand.HeartbeatInput{
			AgentTime: time.Now().UTC(), Capacity: map[string]any{"device_slots": 2},
			Environment: map[string]any{"provider_inventory_complete": complete}, Devices: []hostcommand.DiscoveredDevice{},
		})
		if err != nil {
			t.Fatal(err)
		}
		var lifecycle, health string
		if err := db.Pool().QueryRow(context.Background(), `SELECT lifecycle_status,health_status FROM devices
			WHERE id='ios_device_0000000001'`).Scan(&lifecycle, &health); err != nil {
			t.Fatal(err)
		}
		if !complete && (lifecycle != "ready" || health != "healthy") {
			t.Fatalf("incomplete inventory changed device to %s/%s", lifecycle, health)
		}
		if complete && (lifecycle != "quarantined" || health != "unhealthy") {
			t.Fatalf("complete missing inventory left device at %s/%s", lifecycle, health)
		}
	}
	var events int
	if err := db.Pool().QueryRow(context.Background(), `SELECT count(*) FROM device_health_events
		WHERE device_id='ios_device_0000000001' AND event_type='ios_provider_device_missing'`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 1 {
		t.Fatalf("missing inventory events=%d", events)
	}
}

func openTestDatabase(t *testing.T) *database.DB {
	t.Helper()
	url := os.Getenv("DEVICE_FARM_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("DEVICE_FARM_TEST_DATABASE_URL is not set")
	}
	db, err := database.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func seedHost(t *testing.T, db *database.DB) {
	t.Helper()
	if _, err := db.Pool().Exec(context.Background(), `TRUNCATE TABLE
        device_idempotency_records,device_audit_events,device_health_events,device_sessions,
        device_reservations,device_pool_devices,devices,device_pool_images,device_pools,
        device_host_commands,device_hosts,device_images RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(context.Background(), `INSERT INTO device_hosts
        (id,name,host_type,status) VALUES ('host_000000000000001','command-host','docker_emulator','offline')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool().Exec(context.Background(), `INSERT INTO device_images
		(id,name,docker_image,docker_digest,api_level,abi,resolution,status)
		VALUES ('image_00000000000001','command-image','registry.example/alcor/android-emulator:api34','sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',34,'x86_64','1080x1920','ready')`); err != nil {
		t.Fatal(err)
	}
}

func seedIOSHost(t *testing.T, db *database.DB) {
	t.Helper()
	if _, err := db.Pool().Exec(context.Background(), `TRUNCATE TABLE
		device_idempotency_records,device_audit_events,device_health_events,device_sessions,
		device_reservations,device_pool_devices,devices,device_pool_images,device_pools,
		device_host_commands,device_hosts,device_images RESTART IDENTITY CASCADE;
		INSERT INTO device_hosts(id,name,host_type,host_os,host_arch,status)
		VALUES('ios_host_000000000001','mac-node','appium_device_farm_ios','macos','unknown','offline')`); err != nil {
		t.Fatal(err)
	}
}

func seedDevice(t *testing.T, db *database.DB, id, hostID, providerRef, serial string, adbEndpoint, appiumEndpoint *string, lifecycle, health string) {
	t.Helper()
	if _, err := db.Pool().Exec(context.Background(), `INSERT INTO devices
        (id,host_id,image_id,device_kind,provider_type,provider_ref,lifecycle_mode,serial,adb_endpoint,appium_endpoint,lifecycle_status,health_status)
        VALUES($1,$2,'image_00000000000001','emulator','docker_emulator',$3,'rebuild',$4,$5,$6,$7,$8)`,
		id, hostID, providerRef, serial, adbEndpoint, appiumEndpoint, lifecycle, health); err != nil {
		t.Fatal(err)
	}
}
