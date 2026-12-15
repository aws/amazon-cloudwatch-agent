# JMX Receiver

This receiver is owned and maintained by the CloudWatch Agent maintainers in
[aws/amazon-cloudwatch-agent](https://github.com/aws/amazon-cloudwatch-agent).
Report issues in that repository.

The code originates from the JMX receiver in
[OpenTelemetry Collector Contrib](https://github.com/open-telemetry/opentelemetry-collector-contrib).

| Status        |           |
| ------------- |-----------|
| Stability     | [beta]: metrics   |

[beta]: https://github.com/open-telemetry/opentelemetry-collector/blob/main/docs/component-stability.md#beta

### Overview

The JMX Receiver will work in conjunction with the [OpenTelemetry JMX Metric Gatherer](https://github.com/open-telemetry/opentelemetry-java-contrib/blob/main/jmx-metrics/README.md) (built-in `otel` helper-utilizing Groovy script) or the [OpenTelemetry JMX Scraper](https://github.com/open-telemetry/opentelemetry-java-contrib/tree/main/jmx-scraper) (YAML metrics mapping) to report metrics from a target MBean server.

### Details

This receiver will launch a child JRE process running the corresponding JAR (JMX Metric Gatherer or JMX Scraper) configured with your specified JMX
connection information. It then reports metrics to an implicitly created OTLP receiver.
In order to use you will need to download the most [recent release](https://github.com/open-telemetry/opentelemetry-java-contrib/releases)
of the JMX JAR and configure the receiver with its path. It is assumed that the JRE is
available on your system.

The child JRE process:

- Deserializes only the JDK classes that JMX over RMI uses: RMI stubs, JMX and open MBean
  types, and their `java.lang`, `java.util`, `java.math`, `java.io` and `java.rmi` values and
  exceptions. It rejects other classes.
- Ignores the `JAVA_TOOL_OPTIONS`, `JDK_JAVA_OPTIONS` and `_JAVA_OPTIONS` environment variables.
- Reads its configuration from standard input. The receiver writes no configuration file.
- On Linux, runs as the `cwagent` user when the collector runs as root. If `cwagent` does not
  exist it runs as `nobody`, or as UID and GID 65534 if neither exists. That user must be able
  to read `jar_path`, `additional_jars`, `keystore_path` and `truststore_path`. The receiver
  logs a warning at startup for any of these files the user may not be able to read.
- Runs as the collector's user instead, with a warning in the log, when the collector is not
  permitted to start it as that user or to signal it, for example when an SELinux policy or a
  container does not grant the collector the `setuid`, `setgid` or `kill` capability.

# Configuration

Example configuration:

```yaml
receivers:
  jmx:
    jar_path: /opt/opentelemetry-java-contrib-jmx-metrics.jar
    endpoint: my_jmx_host:12345
    target_system: jvm
    collection_interval: 10s
    initial_delay: 1s
    # optional: the same as specifying OTLP receiver endpoint.
    otlp:
      endpoint: mycollectorotlpreceiver:4317
    username: my_jmx_username
    # determined by the environment variable value
    password: ${env:MY_JMX_PASSWORD}
    resource_attributes:
      my.attr: my.value
      my.other.attr: my.other.value
    log_level: info
    additional_jars:
      - /path/to/other.jar
```

### jar_path (default: `/opt/opentelemetry-java-contrib-jmx-metrics.jar`)

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The path for the JMX JAR (JMX Metric Gatherer or JMX Scraper) to run. This must represent a released version 1.9+ of the jar,
which can be downloaded from [github](https://github.com/open-telemetry/opentelemetry-java-contrib/releases).
If a non-released version is required, you can specify a custom version by providing the sha256 hash of your
custom version of the jar during collector build time using the `ldflags` option.

For the JMX Metric Gatherer:

```bash
go build -ldflags "-X github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver.MetricsGathererHash=<sha256hash>" ...
```

Custom JMX Scraper:

```bash
go build -ldflags "-X github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver.ScraperHash=<sha256hash>" ...
```

### endpoint

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The [JMX Service URL](https://docs.oracle.com/javase/8/docs/api/javax/management/remote/JMXServiceURL.html) or host
and port used to construct the Service URL the JMX client should use. Value must be in the form of
`service:jmx:<protocol>:<sap>` or `host:port`. Values in `host:port` form will be used to create a Service URL of
`service:jmx:rmi:///jndi/rmi://<host>:<port>/jmxrmi`.

When in or coerced to `service:jmx:<protocol>:<sap>` form, corresponds to the `otel.jmx.service.url` property.

_Required._

### target_system

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The built-in target system (or systems) metric gatherer to run. Supported
targets include:

 - [JMX Scraper documentation](https://github.com/open-telemetry/opentelemetry-java-contrib/tree/main/jmx-scraper#configuration-reference)
 - [JMX Gatherer documentation](https://github.com/open-telemetry/opentelemetry-java-contrib/tree/main/jmx-metrics#target-systems)

If additional target systems must be supported (because of a custom jar configured using the
`MetricsGathererHash` build time config), they can be added with another build time flag.

```bash
go build -ldflags "-X github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver.MetricsGathererHash=<sha256hash>
       -X github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver.AdditionalTargetSystems=newtarget,othernewtarget" ...
```

Corresponds to the `otel.jmx.target.system` property.

### target_source

**Supported by:** `jmx-scraper`

Source of metrics definitions to use for `target_system`, supported values are `auto` (default), `instrumentation` and `legacy`. Find more details in the [JMX Scraper documentation](https://github.com/open-telemetry/opentelemetry-java-contrib/tree/main/jmx-scraper#configuration-reference).

### jmx_configs

**Supported by:** `jmx-scraper`

Comma-separated list of paths to custom YAML metrics definition, mandatory when `target_system` is not set.

### collection_interval (default: `10s`)

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The interval time for collecting the metrics to be exported by the JMX JAR within the persistent JRE process.

Corresponds to the `otel.jmx.interval.milliseconds` property.

### initial_delay (default: `1s`)

**Supported by:** `jmx-scraper`, `jmx-gatherer`

Defines how long this receiver waits before starting.

### username

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The username to use for JMX authentication.

Corresponds to the `otel.jmx.username` property.

### password

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The password to use for JMX authentication.

Corresponds to the `otel.jmx.password` property.

### otlp.endpoint (default: `0.0.0.0:<random open port>`)

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The otlp exporter endpoint to which to listen and submit metrics.

Corresponds to the `otel.exporter.otlp.endpoint` property.

### otlp.timeout (default: `5s`)

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The otlp exporter request timeout.

Corresponds to the `otel.exporter.otlp.metric.timeout` property.

### otlp.headers

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The headers to include in otlp metric submission requests.

Corresponds to the `otel.exporter.otlp.metadata` property.

### keystore_path

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The keystore path is required if SSL is enabled on the target JVM.

Corresponds to the `javax.net.ssl.keyStore` property.

### keystore_password

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The keystore file password if required by SSL.

Corresponds to the `javax.net.ssl.keyStorePassword` property.

### keystore_type

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The keystore type if required by SSL.

Corresponds to the `javax.net.ssl.keyStoreType` property.

### truststore_path

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The truststore path if the SSL profile is required.

Corresponds to the `javax.net.ssl.trustStore` property.

### truststore_password

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The truststore file password if required by SSL.

Corresponds to the `javax.net.ssl.trustStorePassword` property.

### truststore_type

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The truststore type if required by SSL.

Corresponds to the `javax.net.ssl.trustStoreType` property.

### remote_profile

**Supported by:** `jmx-scraper`, `jmx-gatherer`

Supported JMX remote profiles are TLS in combination with SASL profiles: SASL/PLAIN, SASL/DIGEST-MD5 and SASL/CRAM-MD5.
Should be one of: `"SASL/PLAIN"`, `"SASL/DIGEST-MD5"`, `"SASL/CRAM-MD5"`, `"TLS SASL/PLAIN"`, `"TLS SASL/DIGEST-MD5"`,
or `"TLS SASL/CRAM-MD5"`, though no enforcement is applied.

Corresponds to the `otel.jmx.remote.profile` property.

### realm

**Supported by:** `jmx-scraper`, `jmx-gatherer`

The realm, as required by remote profile SASL/DIGEST-MD5.

Corresponds to the `otel.jmx.realm` property.

### additional_jars

**Supported by:** `jmx-scraper`, `jmx-gatherer`

Additional JARs to be included in the java command classpath. This is currently only used for support for `wildfly`, where the Additional Jar should be a version of the jboss-client jar found on your wildfly installation.

### resource_attributes

**Supported by:** `jmx-scraper`, `jmx-gatherer`

Map of resource attributes that will be applied to any metrics emitted from the metrics gatherer.

Corresponds to the `otel.resource.attributes` property.

### log_level

**Supported by:** `jmx-gatherer`

SLF4J log level for the JMX metrics gatherer. Must be one of: `"trace"`, `"debug"`, `"info"`, `"warn"`, `"error"`, `"off"`. If not provided, will attempt to match to the current log level of the collector.

Corresponds to the `org.slf4j.simpleLogger.defaultLogLevel` property.

