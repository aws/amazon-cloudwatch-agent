// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package entitystore

import (
	"bytes"
	"context"
	"errors"
	"log"
	"reflect"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/jellydator/ttlcache/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/exp/maps"
	"k8s.io/client-go/rest"

	"github.com/aws/amazon-cloudwatch-agent/cfg/envconfig"
	"github.com/aws/amazon-cloudwatch-agent/internal/ec2metadataprovider"
	"github.com/aws/amazon-cloudwatch-agent/plugins/processors/awsentity/entityattributes"
	"github.com/aws/amazon-cloudwatch-agent/translator/config"
)

type mockServiceProvider struct {
	mock.Mock
}

// This helper function creates a test logger
// so that it can send the log messages into a
// temporary buffer for pattern matching
func CreateTestLogger(buf *bytes.Buffer) *zap.Logger {
	writer := zapcore.AddSync(buf)

	// Create a custom zapcore.Core that writes to the buffer
	encoder := zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
	core := zapcore.NewCore(encoder, writer, zapcore.DebugLevel)
	logger := zap.New(core)
	return logger
}

func (s *mockServiceProvider) startServiceProvider() {}

func (s *mockServiceProvider) addEntryForLogGroup(logGroupName LogGroupName, serviceAttr ServiceAttribute) {
	s.Called(logGroupName, serviceAttr)
}

func (s *mockServiceProvider) addEntryForLogFile(logFileGlob LogFileGlob, serviceAttr ServiceAttribute) {
	s.Called(logFileGlob, serviceAttr)
}

func (s *mockServiceProvider) logFileServiceAttribute(glob LogFileGlob, name LogGroupName) ServiceAttribute {
	args := s.Called(glob, name)
	return args.Get(0).(ServiceAttribute)
}

func (s *mockServiceProvider) getServiceNameAndSource() (string, string) {
	return "test-service-name", "UserConfiguration"
}

func (s *mockServiceProvider) getAutoScalingGroup() string {
	args := s.Called()
	return args.Get(0).(string)
}

func (s *mockServiceProvider) setAutoScalingGroup(asg string) {
	s.Called(asg)
}

type mockMetadataProvider struct {
	InstanceIdentityDocument *imds.InstanceIdentityDocument
	Tags                     map[string]string
	InstanceTagError         bool
	HostnameError            bool
}

var _ ec2metadataprovider.MetadataProvider = (*mockMetadataProvider)(nil)

func mockMetadataProviderFunc(context.Context, *zap.Logger) ec2metadataprovider.MetadataProvider {
	return &mockMetadataProvider{
		Tags: map[string]string{
			"aws:autoscaling:groupName": "ASG-1",
		},
		InstanceIdentityDocument: &imds.InstanceIdentityDocument{
			InstanceID: "i-123456789",
		},
	}
}

func mockMetadataProviderWithAccountId(accountId string) *mockMetadataProvider {
	return &mockMetadataProvider{
		InstanceIdentityDocument: &imds.InstanceIdentityDocument{
			AccountID: accountId,
		},
	}
}

func (m *mockMetadataProvider) Get(context.Context) (imds.InstanceIdentityDocument, error) {
	if m.InstanceIdentityDocument != nil {
		return *m.InstanceIdentityDocument, nil
	}
	return imds.InstanceIdentityDocument{}, errors.New("no instance identity document")
}

func (m *mockMetadataProvider) Hostname(ctx context.Context) (string, error) {
	if m.HostnameError {
		return "", errors.New("hostname unavailable")
	}
	return "MockHostName", nil
}

func (m *mockMetadataProvider) InstanceID(context.Context) (string, error) {
	return "MockInstanceID", nil
}

func (m *mockMetadataProvider) InstanceTags(context.Context) ([]string, error) {
	if m.InstanceTagError {
		return nil, errors.New("an error occurred for instance tag retrieval")
	}
	return maps.Keys(m.Tags), nil
}

func (m *mockMetadataProvider) ClientIAMRole(context.Context) (string, error) {
	return "TestRole", nil
}

func (m *mockMetadataProvider) InstanceTagValue(_ context.Context, tagKey string) (string, error) {
	tag, ok := m.Tags[tagKey]
	if !ok {
		return "", errors.New("tag not found")
	}
	return tag, nil
}

func TestEntityStore_EC2Info(t *testing.T) {
	tests := []struct {
		name         string
		ec2InfoInput EC2Info
		want         EC2Info
	}{
		{
			name: "happypath",
			ec2InfoInput: EC2Info{
				InstanceID: "i-1234567890",
			},
			want: EC2Info{
				InstanceID: "i-1234567890",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &EntityStore{
				ec2Info: tt.ec2InfoInput,
			}
			if got := e.EC2Info(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("EC2Info() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEntityStore_Mode(t *testing.T) {
	tests := []struct {
		name      string
		modeInput string
		want      string
	}{
		{name: "happypath", modeInput: "EC2", want: "EC2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &EntityStore{
				mode: tt.modeInput,
			}
			if got := e.Mode(); got != tt.want {
				t.Errorf("Mode() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEntityStore_KubernetesMode(t *testing.T) {
	tests := []struct {
		name         string
		k8sModeInput string
		want         string
	}{
		{name: "modeEKS", k8sModeInput: config.ModeEKS, want: config.ModeEKS},
		{name: "modeK8sEc2", k8sModeInput: config.ModeK8sEC2, want: config.ModeK8sEC2},
		{name: "modeK8sOnPrem", k8sModeInput: config.ModeK8sOnPrem, want: config.ModeK8sOnPrem},
		{name: "modeNotSet", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &EntityStore{}
			e.kubernetesMode = tt.k8sModeInput
			if got := e.KubernetesMode(); got != tt.want {
				t.Errorf("Kubernetes Mode() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEntityStore_createAttributeMaps(t *testing.T) {
	type fields struct {
		ec2Info  EC2Info
		mode     string
		emptyASG bool
	}
	tests := []struct {
		name   string
		fields fields
		want   map[string]string
	}{
		{
			name: "HappyPath",
			fields: fields{
				ec2Info: EC2Info{
					InstanceID: "i-123456789",
				},
				mode: config.ModeEC2,
			},
			want: map[string]string{
				ASGKey:        "ASG-1",
				InstanceIDKey: "i-123456789",
				PlatformType:  EC2PlatForm,
			},
		},
		{
			name: "HappyPath_AsgMissing",
			fields: fields{
				ec2Info: EC2Info{
					InstanceID: "i-123456789",
				},
				mode:     config.ModeEC2,
				emptyASG: true,
			},
			want: map[string]string{
				InstanceIDKey: "i-123456789",
				PlatformType:  EC2PlatForm,
			},
		},
		{
			name: "HappyPath_InstanceIdAndAsgMissing",
			fields: fields{
				mode:     config.ModeEC2,
				emptyASG: true,
			},
			want: map[string]string{
				PlatformType: EC2PlatForm,
			},
		},
		{
			name: "NonEC2",
			fields: fields{
				ec2Info: EC2Info{
					InstanceID: "i-123456789",
				},
				mode: config.ModeOnPrem,
			},
			want: map[string]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &EntityStore{
				ec2Info: tt.fields.ec2Info,
				mode:    tt.fields.mode,
			}
			sp := new(mockServiceProvider)
			if tt.fields.emptyASG {
				sp.On("getAutoScalingGroup").Return("")
			} else {
				sp.On("getAutoScalingGroup").Return("ASG-1")
			}
			e.serviceprovider = sp
			assert.Equalf(t, tt.want, e.createAttributeMap(), "createAttributeMap()")
		})
	}
}

func TestEntityStore_createServiceKeyAttributes(t *testing.T) {
	tests := []struct {
		name        string
		serviceAttr ServiceAttribute
		want        map[string]string
	}{
		{
			name:        "NameAndEnvironmentSet",
			serviceAttr: ServiceAttribute{ServiceName: "test-service", Environment: "test-environment"},
			want: map[string]string{
				entityattributes.DeploymentEnvironment: "test-environment",
				entityattributes.ServiceName:           "test-service",
				entityattributes.EntityType:            Service,
			},
		},
		{
			name:        "OnlyNameSet",
			serviceAttr: ServiceAttribute{ServiceName: "test-service"},
			want: map[string]string{
				entityattributes.ServiceName: "test-service",
				entityattributes.EntityType:  Service,
			},
		},
		{
			name:        "OnlyEnvironmentSet",
			serviceAttr: ServiceAttribute{Environment: "test-environment"},
			want: map[string]string{
				entityattributes.DeploymentEnvironment: "test-environment",
				entityattributes.EntityType:            Service,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &EntityStore{}
			assert.Equalf(t, tt.want, e.createServiceKeyAttributes(tt.serviceAttr), "createServiceKeyAttributes()")
		})
	}
}

func TestEntityStore_createLogFileRID(t *testing.T) {
	instanceId := "i-abcd1234"
	accountId := "123456789012"
	glob := LogFileGlob("glob")
	group := LogGroupName("group")
	serviceAttr := ServiceAttribute{
		ServiceName:       "test-service",
		ServiceNameSource: ServiceNameSourceUserConfiguration,
		Environment:       "test-environment",
	}
	sp := new(mockServiceProvider)
	sp.On("logFileServiceAttribute", glob, group).Return(serviceAttr)
	sp.On("getAutoScalingGroup").Return("ASG-1")
	e := EntityStore{
		mode:            config.ModeEC2,
		ec2Info:         EC2Info{InstanceID: instanceId, AccountID: accountId},
		serviceprovider: sp,
	}

	entity := e.CreateLogFileEntity(glob, group)

	expectedEntity := types.Entity{
		KeyAttributes: map[string]string{
			entityattributes.DeploymentEnvironment: "test-environment",
			entityattributes.ServiceName:           "test-service",
			entityattributes.EntityType:            Service,
			entityattributes.AwsAccountId:          accountId,
		},
		Attributes: map[string]string{
			InstanceIDKey:                     instanceId,
			ServiceNameSourceKey:              ServiceNameSourceUserConfiguration,
			PlatformType:                      EC2PlatForm,
			entityattributes.AutoscalingGroup: "ASG-1",
		},
	}
	assert.Equal(t, expectedEntity.KeyAttributes, entity.KeyAttributes)
	assert.Equal(t, expectedEntity.Attributes, entity.Attributes)
}

func TestEntityStore_createLogFileRID_ServiceProviderIsEmpty(t *testing.T) {
	instanceId := "i-abcd1234"
	glob := LogFileGlob("glob")
	group := LogGroupName("group")
	e := EntityStore{
		mode:    config.ModeEC2,
		ec2Info: EC2Info{InstanceID: instanceId},
	}

	entity := e.CreateLogFileEntity(glob, group)

	assert.Nil(t, entity)
}

func TestEntityStore_addServiceAttrEntryForLogFile(t *testing.T) {
	sp := new(mockServiceProvider)
	e := EntityStore{serviceprovider: sp}

	key := LogFileGlob("/opt/aws/amazon-cloudwatch-agent/logs/amazon-cloudwatch-agent.log")
	serviceAttr := ServiceAttribute{
		ServiceName:       "test",
		ServiceNameSource: ServiceNameSourceUserConfiguration,
		Environment:       "ec2:test",
	}
	sp.On("addEntryForLogFile", key, serviceAttr).Return()
	e.AddServiceAttrEntryForLogFile(key, "test", "ec2:test")

	sp.AssertExpectations(t)
}

func TestEntityStore_addServiceAttrEntryForLogGroup(t *testing.T) {
	sp := new(mockServiceProvider)
	e := EntityStore{serviceprovider: sp}

	key := LogGroupName("TestLogGroup")
	serviceAttr := ServiceAttribute{
		ServiceName:       "test",
		ServiceNameSource: ServiceNameSourceInstrumentation,
		Environment:       "ec2:test",
	}
	sp.On("addEntryForLogGroup", key, serviceAttr).Return()
	e.AddServiceAttrEntryForLogGroup(key, "test", "ec2:test")

	sp.AssertExpectations(t)
}

func TestEntityStore_AddAndGetPodServiceEnvironmentMapping(t *testing.T) {
	logger, _ := zap.NewProduction()
	tests := []struct {
		name string
		want *ttlcache.Cache[string, ServiceEnvironment]
		eks  *eksInfo
	}{
		{
			name: "HappyPath",
			want: setupTTLCacheForTesting(map[string]ServiceEnvironment{
				"pod1": {
					ServiceName:       "service1",
					Environment:       "env1",
					ServiceNameSource: ServiceNameSourceK8sWorkload,
				},
			}, ttlDuration),
			eks: newEKSInfo(logger),
		},
		{
			name: "Empty EKS Info",
			want: setupTTLCacheForTesting(map[string]ServiceEnvironment{}, ttlDuration),
			eks:  nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := EntityStore{eksInfo: tt.eks}
			e.AddPodServiceEnvironmentMapping("pod1", "service1", "env1", ServiceNameSourceK8sWorkload)
			for pod, se := range tt.want.Items() {
				assert.Equal(t, se.Value(), e.GetPodServiceEnvironmentMapping().Get(pod).Value())
			}
			assert.Equal(t, tt.want.Len(), e.GetPodServiceEnvironmentMapping().Len())
		})
	}
}

func TestEntityStore_ClearTerminatedPodsFromServiceMap(t *testing.T) {
	logger, _ := zap.NewProduction()
	tests := []struct {
		name            string
		podToServiceMap *ttlcache.Cache[string, ServiceEnvironment]
		want            *ttlcache.Cache[string, ServiceEnvironment]
		eks             *eksInfo
	}{
		{
			name: "HappyPath_NoClear",
			podToServiceMap: setupTTLCacheForTesting(map[string]ServiceEnvironment{
				"pod1": {
					ServiceName: "service1",
					Environment: "env1",
				},
			}, ttlDuration),
			want: setupTTLCacheForTesting(map[string]ServiceEnvironment{
				"pod1": {
					ServiceName: "service1",
					Environment: "env1",
				},
			}, ttlDuration),
			eks: newEKSInfo(logger),
		},
		{
			name: "HappyPath_Clear",
			podToServiceMap: setupTTLCacheForTesting(map[string]ServiceEnvironment{
				"pod1": {
					ServiceName: "service1",
					Environment: "env1",
				},
			}, time.Nanosecond),
			want: setupTTLCacheForTesting(map[string]ServiceEnvironment{}, time.Nanosecond),
			eks:  newEKSInfo(logger),
		},
		{
			name: "Empty EKS Info",
			want: setupTTLCacheForTesting(map[string]ServiceEnvironment{}, ttlDuration),
			eks:  nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := EntityStore{eksInfo: tt.eks}
			if tt.eks != nil {
				e.eksInfo.podToServiceEnvMap = tt.podToServiceMap
				go e.eksInfo.podToServiceEnvMap.Start()
			}
			//sleep for 1 second to allow the cache to update
			time.Sleep(1 * time.Second)
			for pod, se := range tt.want.Items() {
				assert.Equal(t, se.Value(), e.GetPodServiceEnvironmentMapping().Get(pod).Value())
			}
			if tt.eks != nil {
				e.eksInfo.podToServiceEnvMap.Stop()
			}
			assert.Equal(t, tt.want.Len(), e.GetPodServiceEnvironmentMapping().Len())
		})
	}
}

func TestEntityStore_StartPodToServiceEnvironmentMappingTtlCache(t *testing.T) {
	e := EntityStore{eksInfo: newEKSInfo(zap.NewExample())}
	e.done = make(chan struct{})
	e.eksInfo.podToServiceEnvMap = setupTTLCacheForTesting(map[string]ServiceEnvironment{}, 500*time.Millisecond)

	go e.StartPodToServiceEnvironmentMappingTtlCache()
	assert.Equal(t, 0, e.GetPodServiceEnvironmentMapping().Len())
	e.AddPodServiceEnvironmentMapping("pod", "service", "env", "Instrumentation")
	assert.Equal(t, 1, e.GetPodServiceEnvironmentMapping().Len())

	// sleep for 1 second to allow the cache to update
	time.Sleep(time.Second)

	//cache should be cleared
	assert.Equal(t, 0, e.GetPodServiceEnvironmentMapping().Len())

}

func TestEntityStore_StopPodToServiceEnvironmentMappingTtlCache(t *testing.T) {
	e := EntityStore{eksInfo: newEKSInfo(zap.NewExample())}
	e.done = make(chan struct{})
	e.eksInfo.podToServiceEnvMap = setupTTLCacheForTesting(map[string]ServiceEnvironment{}, time.Second)
	e.logger = zap.NewNop()

	go e.StartPodToServiceEnvironmentMappingTtlCache()
	assert.Equal(t, 0, e.GetPodServiceEnvironmentMapping().Len())
	e.AddPodServiceEnvironmentMapping("pod", "service", "env", "Instrumentation")
	assert.Equal(t, 1, e.GetPodServiceEnvironmentMapping().Len())

	time.Sleep(time.Millisecond)
	assert.NoError(t, e.Shutdown(context.TODO()))
	//cache should be cleared
	time.Sleep(500 * time.Millisecond)
	assert.Equal(t, 1, e.GetPodServiceEnvironmentMapping().Len())
}

func TestEntityStore_GetMetricServiceNameSource(t *testing.T) {
	instanceId := "i-abcd1234"
	accountId := "123456789012"
	sp := new(mockServiceProvider)
	e := EntityStore{
		mode:             config.ModeEC2,
		ec2Info:          EC2Info{InstanceID: instanceId},
		serviceprovider:  sp,
		metadataprovider: mockMetadataProviderWithAccountId(accountId),
	}

	serviceName, serviceNameSource := e.GetMetricServiceNameAndSource()

	assert.Equal(t, "test-service-name", serviceName)
	assert.Equal(t, "UserConfiguration", serviceNameSource)
}

func TestEntityStore_GetMetricServiceNameSource_ServiceProviderEmpty(t *testing.T) {
	instanceId := "i-abcd1234"
	accountId := "123456789012"
	e := EntityStore{
		mode:             config.ModeEC2,
		ec2Info:          EC2Info{InstanceID: instanceId},
		metadataprovider: mockMetadataProviderWithAccountId(accountId),
	}

	serviceName, serviceNameSource := e.GetMetricServiceNameAndSource()

	assert.Equal(t, "", serviceName)
	assert.Equal(t, "", serviceNameSource)
}

func TestEntityStore_LogMessageDoesNotIncludeResourceInfo(t *testing.T) {
	type args struct {
		metadataProvider ec2metadataprovider.MetadataProvider
		mode             string
		kubernetesMode   string
	}
	tests := []struct {
		name string
		args args
	}{
		{
			name: "AutoScalingGroupWithInstanceTagsEC2",
			args: args{
				mode: config.ModeEC2,
			},
		},
		{
			name: "AutoScalingGroupWithInstanceTagsEKS",
			args: args{
				kubernetesMode: config.ModeEKS,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a buffer to capture the logger output
			var buf bytes.Buffer

			logger := CreateTestLogger(&buf)
			done := make(chan struct{})
			config := &Config{
				Mode:           tt.args.mode,
				KubernetesMode: tt.args.kubernetesMode,
			}
			getMetaDataProvider = mockMetadataProviderFunc
			es := &EntityStore{
				logger:           logger,
				done:             done,
				metadataprovider: tt.args.metadataProvider,
				config:           config,
			}
			go es.Start(context.TODO(), nil)
			time.Sleep(2 * time.Second)

			logOutput := buf.String()
			log.Println(logOutput)
			assertIfNonEmpty(t, logOutput, es.ec2Info.GetInstanceID())
			assertIfNonEmpty(t, logOutput, es.GetAutoScalingGroup())
			assertIfNonEmpty(t, logOutput, es.ec2Info.GetAccountID())
			assert.True(t, es.ready.Load(), "EntityStore should be ready")
		})
	}
}

func TestEntityStore_ServiceProviderInDifferentEnv(t *testing.T) {
	type args struct {
		mode           string
		kubernetesMode string
	}
	tests := []struct {
		name string
		args args
	}{
		{
			name: "EC2inEKS",
			args: args{
				mode:           config.ModeEC2,
				kubernetesMode: config.ModeEKS,
			},
		},
		{
			name: "EC2Only",
			args: args{
				mode: config.ModeEC2,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {

			esConfig := &Config{
				Mode:           tt.args.mode,
				KubernetesMode: tt.args.kubernetesMode,
			}
			getMetaDataProvider = mockMetadataProviderFunc
			e := EntityStore{
				logger: zap.NewNop(),
				config: esConfig,
			}
			e.Start(context.TODO(), nil)
			time.Sleep(3 * time.Second)

			name, source := e.serviceprovider.getServiceNameAndSource()
			if tt.args.mode == config.ModeEC2 && tt.args.kubernetesMode != "" {
				assert.Equal(t, name, ServiceNameUnknown)
				assert.Equal(t, source, ServiceNameSourceUnknown)
			} else if tt.args.mode == config.ModeEC2 && tt.args.kubernetesMode == "" {
				assert.Equal(t, name, "TestRole")
				assert.Equal(t, source, ServiceNameSourceClientIamRole)
			}

		})
	}

}

func TestEntityStore_SetAutoScalingGroup(t *testing.T) {
	e := &EntityStore{}
	sp := new(mockServiceProvider)
	sp.On("setAutoScalingGroup", "asg-name").Return()
	e.serviceprovider = sp

	e.SetAutoScalingGroup("asg-name")

	sp.AssertExpectations(t)
}

func assertIfNonEmpty(t *testing.T, message string, pattern string) {
	if pattern != "" {
		assert.NotContains(t, message, pattern)
	}
}

func TestStartLeaseWriter_MissingNodeName(t *testing.T) {
	origGetEnv := getEnv
	defer func() { getEnv = origGetEnv }()
	getEnv = func(_ string) string { return "" }

	logger, _ := zap.NewDevelopment()
	e := &EntityStore{logger: logger}
	e.startLeaseWriter(&e.ec2Info, nil)
	assert.Nil(t, e.leaseWriter, "leaseWriter should be nil when K8S_NODE_NAME is missing")
}

func TestStartLeaseWriter_K8sConfigFailure(t *testing.T) {
	origGetEnv := getEnv
	origGetK8sConfig := getK8sConfig
	defer func() {
		getEnv = origGetEnv
		getK8sConfig = origGetK8sConfig
	}()
	getEnv = func(key string) string {
		switch key {
		case "K8S_NODE_NAME":
			return "test-node"
		case "K8S_NAMESPACE":
			return "amazon-cloudwatch"
		}
		return ""
	}
	getK8sConfig = func() (*rest.Config, error) {
		return nil, errors.New("not in cluster")
	}

	core, logs := observer.New(zap.ErrorLevel)
	logger := zap.New(core)
	e := &EntityStore{logger: logger}
	e.startLeaseWriter(&e.ec2Info, nil)
	assert.Nil(t, e.leaseWriter, "leaseWriter should be nil when K8s config fails")
	require.Equal(t, 1, logs.Len())
	assert.Contains(t, logs.All()[0].Message, "Failed to create in-cluster K8s config for LeaseWriter")
}

func TestStartLeaseWriter_DefaultNamespace(t *testing.T) {
	origGetEnv := getEnv
	origGetK8sConfig := getK8sConfig
	defer func() {
		getEnv = origGetEnv
		getK8sConfig = origGetK8sConfig
	}()
	getEnv = func(key string) string {
		if key == "K8S_NODE_NAME" {
			return "test-node"
		}
		return "" // K8S_NAMESPACE not set — exercises the default "amazon-cloudwatch" code path
	}
	getK8sConfig = func() (*rest.Config, error) {
		return nil, errors.New("not in cluster")
	}

	core, logs := observer.New(zap.ErrorLevel)
	logger := zap.New(core)
	e := &EntityStore{logger: logger}
	e.startLeaseWriter(&e.ec2Info, nil)
	// K8s config fails after the default namespace is applied. The error log
	// confirms we reached the K8s config step (past the namespace default).
	assert.Nil(t, e.leaseWriter)
	require.Equal(t, 1, logs.Len())
	assert.Contains(t, logs.All()[0].Message, "Failed to create in-cluster K8s config for LeaseWriter")
}

func TestStart_LeaseWriterHostInfoByMode(t *testing.T) {
	origGetEnv, origGetK8sConfig := getEnv, getK8sConfig
	origAzure, origGCE := newAzureHostInfo, newGCEHostInfo
	defer func() {
		getEnv, getK8sConfig = origGetEnv, origGetK8sConfig
		newAzureHostInfo, newGCEHostInfo = origAzure, origGCE
	}()
	getK8sConfig = func() (*rest.Config, error) { return nil, errors.New("not in cluster") }

	tests := []struct {
		name      string
		mode      string
		k8sMode   string
		ciVersion string
		wantAzure bool
		wantGCE   bool
	}{
		{name: "AKS", mode: config.ModeAzureVM, k8sMode: config.ModeAKS, ciVersion: "1", wantAzure: true},
		{name: "GKE", mode: config.ModeGCE, k8sMode: config.ModeGKE, ciVersion: "1", wantGCE: true},
		{name: "Azure VM without Kubernetes", mode: config.ModeAzureVM, ciVersion: "1"},
		{name: "GCE VM without Kubernetes", mode: config.ModeGCE, ciVersion: "1"},
		// Legacy Container Insights alone loads the extension without OTEL_CI_VERSION; the writer still runs.
		{name: "AKS without OTEL_CI_VERSION", mode: config.ModeAzureVM, k8sMode: config.ModeAKS, wantAzure: true},
		{name: "GKE without OTEL_CI_VERSION", mode: config.ModeGCE, k8sMode: config.ModeGKE, wantGCE: true},
		{name: "Azure VM without Kubernetes or OTEL_CI_VERSION", mode: config.ModeAzureVM},
		{name: "GCE VM without Kubernetes or OTEL_CI_VERSION", mode: config.ModeGCE},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var azureCalls, gceCalls int
			newAzureHostInfo = func(<-chan struct{}, *zap.Logger) HostInfo { azureCalls++; return &cloudHostInfo{} }
			newGCEHostInfo = func(<-chan struct{}, *zap.Logger) HostInfo { gceCalls++; return &cloudHostInfo{} }
			getEnv = func(key string) string {
				switch key {
				case envconfig.OtelCIVersion:
					return tt.ciVersion
				case "K8S_NODE_NAME":
					return "node-1"
				}
				return ""
			}

			e := &EntityStore{
				logger: zap.NewNop(),
				config: &Config{Mode: tt.mode, KubernetesMode: tt.k8sMode},
			}
			require.NoError(t, e.Start(context.Background(), nil))
			t.Cleanup(func() { _ = e.Shutdown(context.Background()) })

			assert.Equal(t, tt.wantAzure, azureCalls == 1, "azure host info")
			assert.Equal(t, tt.wantGCE, gceCalls == 1, "gce host info")
		})
	}
}
