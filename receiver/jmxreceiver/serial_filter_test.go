// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package jmxreceiver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"

	"github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver/internal/metadata"
	"github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver/internal/subprocess"
)

func TestSubprocessConfig(t *testing.T) {
	config := &Config{JARPath: "testdata/fake_jmx.jar", AdditionalJars: []string{"testdata/fake_additional.jar"}}
	receiver := newJMXMetricReceiver(receivertest.NewNopSettings(metadata.Type), config, consumertest.NewNop())
	credential := &subprocess.Credential{UID: 990, GID: 991}
	javaConfig := "otel.jmx.service.url = service:jmx:rmi:///jndi/rmi://localhost:2030/jmxrmi\n"

	got := receiver.subprocessConfig(javaConfig, credential)

	require.Equal(t, "java", got.ExecutablePath)
	require.Equal(t, "-Djdk.serialFilter="+serialFilter, got.Args[0])
	require.Equal(t, []string{"-config", "-"}, got.Args[len(got.Args)-2:])
	require.Equal(t, javaConfig, got.StdInContents)
	require.Same(t, credential, got.Credential)
	require.Equal(t, "testdata/fake_jmx.jar:testdata/fake_additional.jar", got.EnvironmentVariables["CLASSPATH"])
	for _, name := range []string{"JAVA_TOOL_OPTIONS", "JDK_JAVA_OPTIONS", "_JAVA_OPTIONS", "LD_PRELOAD"} {
		value, ok := got.EnvironmentVariables[name]
		require.True(t, ok, name)
		require.Empty(t, value, name)
	}
}

const serialFilterCheckSource = `
import java.io.*;
import java.util.*;
import javax.management.ObjectName;
import javax.management.openmbean.*;

public class SerialFilterCheck {
    static String check(Object o) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(o);
        }
        try (ObjectInputStream in = new ObjectInputStream(new ByteArrayInputStream(bytes.toByteArray()))) {
            in.readObject();
            return "allowed";
        } catch (InvalidClassException e) {
            return "rejected";
        }
    }

    public static void main(String[] args) throws Exception {
        CompositeType type = new CompositeType("usage", "usage", new String[] {"used"}, new String[] {"used"},
            new OpenType<?>[] {SimpleType.LONG});
        Object[] objects = {
            new ObjectName("java.lang:type=Memory"),
            new CompositeDataSupport(type, new String[] {"used"}, new Object[] {1L}),
            new TreeMap<>(Map.of("a", new String[] {"b"})),
            new long[] {1L},
            new java.math.BigDecimal("1.5"),
            new IOException("server error"),
            new java.net.URI("http://localhost"),
            new java.util.concurrent.ConcurrentHashMap<String, String>(),
        };
        for (Object o : objects) {
            System.out.println(o.getClass().getName() + " " + check(o));
        }
    }
}
`

// TestSerialFilter runs the filter in a JVM. It needs Java 11 or later on PATH, for launching a
// single source file.
func TestSerialFilter(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	source := filepath.Join(t.TempDir(), "SerialFilterCheck.java")
	require.NoError(t, os.WriteFile(source, []byte(serialFilterCheckSource), 0o600))

	out, err := exec.Command(java, "-Djdk.serialFilter="+serialFilter, source).CombinedOutput()
	if strings.Contains(string(out), "Could not find or load main class") {
		t.Skip("java on PATH cannot launch a source file; needs Java 11 or later")
	}
	require.NoError(t, err, string(out))

	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if class, result, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			got[class] = result
		}
	}
	require.Equal(t, map[string]string{
		"javax.management.ObjectName":                     "allowed",
		"javax.management.openmbean.CompositeDataSupport": "allowed",
		"java.util.TreeMap":                               "allowed",
		"[J":                                              "allowed",
		"java.math.BigDecimal":                            "allowed",
		"java.io.IOException":                             "allowed",
		"java.net.URI":                                    "rejected",
		"java.util.concurrent.ConcurrentHashMap":          "rejected",
	}, got)
}
