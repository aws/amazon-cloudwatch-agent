// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package jmxreceiver // import "github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver"

// serialFilter is the jdk.serialFilter pattern for the JMX subprocess. It limits the classes the
// subprocess deserializes from the monitored endpoint to the JDK types JMX over RMI uses:
//   - RMI stubs, static or dynamic proxy (java.lang.reflect.Proxy plus the generated proxy
//     classes, named jdk.proxyN.$ProxyN on Java 16 and later and com.sun.proxy.$ProxyN before),
//   - JMX and open MBean types, and the java.lang, java.util and java.math values they carry,
//   - the java.io and java.rmi exceptions a server returns.
//
// Patterns ending in ".*" match one package and ".**" match its subpackages too. The final "!*"
// rejects every other class.
const serialFilter = "java.lang.*;java.lang.reflect.Proxy;jdk.proxy*;com.sun.proxy.*;" +
	"java.io.*;java.util.*;java.math.*;java.rmi.**;" +
	"javax.management.**;javax.rmi.ssl.*;sun.rmi.**;!*"
