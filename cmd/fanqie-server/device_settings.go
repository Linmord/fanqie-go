package main

import "fanqie-go/internal/appapi"

func (g *gateway) mDeviceRegistration(map[string]any) (any, error) {
	return g.svc.DeviceRegistration()
}

func (g *gateway) mRenewDevice(map[string]any) (any, error) {
	return g.svc.RenewDevice()
}

func (g *gateway) mSetDeviceIdentity(p map[string]any) (any, error) {
	return g.svc.SetDeviceIdentity(
		pickS(p, "deviceId", "device_id"),
		pickS(p, "installId", "install_id", "iid"),
	)
}

func (g *gateway) mUpdateDeviceProfile(p map[string]any) (any, error) {
	return g.svc.UpdateCurrentDeviceProfile(deviceProfileInput(p))
}

func deviceProfileInput(p map[string]any) appapi.DeviceProfileInput {
	if nested, ok := p["profile"].(map[string]any); ok {
		p = nested
	}
	return appapi.DeviceProfileInput{
		Brand:      pickS(p, "brand"),
		Model:      pickS(p, "model"),
		OsVersion:  pickS(p, "osVersion", "os_version"),
		OsAPI:      pickN(p, "osApi", "os_api"),
		BuildID:    pickS(p, "buildId", "build_id"),
		Resolution: pickS(p, "resolution"),
		Dpi:        pickS(p, "dpi"),
		Language:   pickS(p, "language"),
		CpuAbi:     pickS(p, "cpuAbi", "cpu_abi"),
	}
}
