//go:build linux

package linux

import (
	"errors"
	"testing"
)

func validCgroupV2Layout() CgroupV2Layout {
	return CgroupV2Layout{
		ServiceRoot:       "/system.slice/pride-host.service",
		HostControl:       "/system.slice/pride-host.service/host-control",
		RuntimeRoot:       "/system.slice/pride-host.service/runtime-abc123",
		Bootstrap:         "/system.slice/pride-host.service/runtime-abc123/bootstrap",
		PayloadDelegation: "/system.slice/pride-host.service/runtime-abc123/payload-delegation",
		Payload:           "/system.slice/pride-host.service/runtime-abc123/payload-delegation/payload",
	}
}

func TestValidateCgroupV2LayoutAcceptsExpectedTopology(t *testing.T) {
	if err := ValidateCgroupV2Layout(validCgroupV2Layout()); err != nil {
		t.Fatalf("valid layout rejected: %v", err)
	}
}

func TestValidateCgroupV2LayoutRejectsInvalidTopology(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*CgroupV2Layout)
	}{
		{
			name: "relative service root",
			mutate: func(layout *CgroupV2Layout) {
				layout.ServiceRoot = "system.slice/pride-host.service"
			},
		},
		{
			name: "unclean runtime path",
			mutate: func(layout *CgroupV2Layout) {
				layout.RuntimeRoot = "/system.slice/pride-host.service/runtime/../other"
			},
		},
		{
			name: "Host control outside service root",
			mutate: func(layout *CgroupV2Layout) {
				layout.HostControl = "/user.slice/host-control"
			},
		},
		{
			name: "runtime root nested under Host control",
			mutate: func(layout *CgroupV2Layout) {
				layout.RuntimeRoot = layout.HostControl + "/runtime"
			},
		},
		{
			name: "Bootstrap not direct child",
			mutate: func(layout *CgroupV2Layout) {
				layout.Bootstrap = layout.RuntimeRoot + "/nested/bootstrap"
			},
		},
		{
			name: "payload delegation not sibling",
			mutate: func(layout *CgroupV2Layout) {
				layout.PayloadDelegation = layout.Bootstrap + "/payload-delegation"
			},
		},
		{
			name: "payload outside delegation",
			mutate: func(layout *CgroupV2Layout) {
				layout.Payload = layout.RuntimeRoot + "/payload"
			},
		},
		{
			name: "aliased payload and bootstrap",
			mutate: func(layout *CgroupV2Layout) {
				layout.Payload = layout.Bootstrap
			},
		},
		{
			name: "root path",
			mutate: func(layout *CgroupV2Layout) {
				layout.Payload = "/"
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			layout := validCgroupV2Layout()
			test.mutate(&layout)
			if err := ValidateCgroupV2Layout(layout); !errors.Is(err, ErrInvalidCgroupV2Layout) {
				t.Fatalf("error = %v, want ErrInvalidCgroupV2Layout", err)
			}
		})
	}
}

func TestValidateCgroupV2LayoutRejectsEveryAliasedBoundary(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*CgroupV2Layout)
	}{
		{"Host control aliases service root", func(v *CgroupV2Layout) { v.HostControl = v.ServiceRoot }},
		{"runtime aliases service root", func(v *CgroupV2Layout) { v.RuntimeRoot = v.ServiceRoot }},
		{"Bootstrap aliases runtime root", func(v *CgroupV2Layout) { v.Bootstrap = v.RuntimeRoot }},
		{"delegation aliases runtime root", func(v *CgroupV2Layout) { v.PayloadDelegation = v.RuntimeRoot }},
		{"payload aliases delegation", func(v *CgroupV2Layout) { v.Payload = v.PayloadDelegation }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			layout := validCgroupV2Layout()
			test.mutate(&layout)
			if err := ValidateCgroupV2Layout(layout); !errors.Is(err, ErrInvalidCgroupV2Layout) {
				t.Fatalf("error = %v, want ErrInvalidCgroupV2Layout", err)
			}
		})
	}
}
