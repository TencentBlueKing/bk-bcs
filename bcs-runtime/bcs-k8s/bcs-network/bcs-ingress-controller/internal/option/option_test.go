/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 * http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing, software distributed under
 * the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the specific language governing permissions and
 * limitations under the License.
 */

package option

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestCertificateCheckEnabledDefault(t *testing.T) {
	var op ControllerOption
	if op.CertificateCheckEnabled {
		t.Fatal("CertificateCheckEnabled should default to false")
	}
}

func TestCertificateCheckEnabledFlag(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	var enabled bool
	fs.BoolVar(&enabled, "certificate_check_enabled", false,
		"if true, register certificate expiry checker for tencentcloud")

	if err := fs.Parse([]string{}); err != nil {
		t.Fatalf("parse empty args failed: %v", err)
	}
	if enabled {
		t.Fatal("certificate_check_enabled should default to false")
	}

	if err := fs.Parse([]string{"--certificate_check_enabled=true"}); err != nil {
		t.Fatalf("parse enabled flag failed: %v", err)
	}
	if !enabled {
		t.Fatal("certificate_check_enabled=true should set enabled to true")
	}
}

func TestPendingRetryInterval(t *testing.T) {
	if interval, helper := os.LookupEnv("TEST_PENDING_RETRY_INTERVAL"); helper {
		flag.CommandLine = flag.NewFlagSet("controller", flag.ExitOnError)
		os.Args = []string{"controller"}
		if interval != "default" {
			os.Args = append(os.Args, "--pending_retry_interval="+interval)
		}
		var op ControllerOption
		op.BindFromCommandLine()
		fmt.Print(op.PendingRetryInterval)
		os.Exit(0)
	}

	for _, tc := range []struct {
		name, interval, want string
		invalid              bool
	}{
		{name: "default", interval: "default", want: "10s"},
		{name: "explicit", interval: "2.5s", want: "2.5s"},
		{name: "no upper limit", interval: "10m", want: "10m0s"},
		{name: "invalid", interval: "invalid", invalid: true},
		{name: "empty", interval: "", invalid: true},
		{name: "zero", interval: "0s", invalid: true},
		{name: "negative", interval: "-1s", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestPendingRetryInterval$")
			cmd.Env = append(os.Environ(), "TEST_PENDING_RETRY_INTERVAL="+tc.interval)
			output, err := cmd.CombinedOutput()
			if tc.invalid {
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
					t.Fatalf("invalid interval must exit 1: %v, output %s", err, output)
				}
				if !strings.Contains(string(output), "pending_retry_interval") {
					t.Fatalf("missing flag diagnostic: %s", output)
				}
				return
			}
			if err != nil || string(output) != tc.want {
				t.Fatalf("interval = %q, err = %v, want %q", output, err, tc.want)
			}
		})
	}
}
