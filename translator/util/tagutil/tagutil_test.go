// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package tagutil

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

// MockEC2TagsClient is a mock implementation for testing
type MockEC2TagsClient struct {
	mock.Mock
}

func (m *MockEC2TagsClient) DescribeTags(ctx context.Context, input *ec2.DescribeTagsInput, _ ...func(*ec2.Options)) (*ec2.DescribeTagsOutput, error) {
	args := m.Called(ctx, input)
	return args.Get(0).(*ec2.DescribeTagsOutput), args.Error(1)
}

func TestGetAutoScalingGroupName(t *testing.T) {
	ResetTagsCache()

	mockClient := &MockEC2TagsClient{}
	mockTags := []types.TagDescription{
		{
			Key:   aws.String("aws:autoscaling:groupName"),
			Value: aws.String("my-asg-group"),
		},
		{
			Key:   aws.String("Name"),
			Value: aws.String("test-instance"),
		},
	}

	mockOutput := &ec2.DescribeTagsOutput{
		Tags: mockTags,
	}

	mockClient.On("DescribeTags", mock.Anything, mock.Anything).Return(mockOutput, nil)

	SetEC2APIProviderForTesting(func() ec2.DescribeTagsAPIClient {
		return mockClient
	})

	result := GetAutoScalingGroupName(t.Context(), "i-1234567890abcdef0")
	assert.Equal(t, "my-asg-group", result)
	mockClient.AssertExpectations(t)

	// Clean up
	ResetEC2APIProvider()
	ResetTagsCache()
}

func TestGetEKSClusterName(t *testing.T) {
	ResetTagsCache()

	mockClient := &MockEC2TagsClient{}
	mockTags := []types.TagDescription{
		{
			Key:   aws.String("kubernetes.io/cluster/my-eks-cluster"),
			Value: aws.String("owned"),
		},
		{
			Key:   aws.String("Name"),
			Value: aws.String("test-instance"),
		},
	}

	mockOutput := &ec2.DescribeTagsOutput{
		Tags: mockTags,
	}

	mockClient.On("DescribeTags", mock.Anything, mock.Anything).Return(mockOutput, nil)

	SetEC2APIProviderForTesting(func() ec2.DescribeTagsAPIClient {
		return mockClient
	})

	result := GetEKSClusterName(t.Context(), "i-1234567890abcdef0")
	assert.Equal(t, "my-eks-cluster", result)
	mockClient.AssertExpectations(t)

	// Clean up
	ResetEC2APIProvider()
	ResetTagsCache()
}

func TestGetEKSClusterName_EmptyResult(t *testing.T) {
	ResetTagsCache()

	mockClient := &MockEC2TagsClient{}
	mockOutput := &ec2.DescribeTagsOutput{
		Tags: []types.TagDescription{},
	}

	mockClient.On("DescribeTags", mock.Anything, mock.Anything).Return(mockOutput, nil)
	SetEC2APIProviderForTesting(func() ec2.DescribeTagsAPIClient {
		return mockClient
	})

	result := GetEKSClusterName(t.Context(), "i-1234567890abcdef0")
	assert.Equal(t, "", result)

	// Clean up
	ResetEC2APIProvider()
	ResetTagsCache()
}
func TestGetAutoScalingGroupName_DescribeTagsFails(t *testing.T) {
	ResetTagsCache()
	mockClient := &MockEC2TagsClient{}
	mockClient.On("DescribeTags", mock.Anything, mock.Anything).
		Return((*ec2.DescribeTagsOutput)(nil), errors.New("UnauthorizedOperation"))
	SetEC2APIProviderForTesting(func() ec2.DescribeTagsAPIClient {
		return mockClient
	})
	defer func() {
		ResetEC2APIProvider()
		ResetTagsCache()
	}()

	assert.NotPanics(t, func() {
		assert.Equal(t, "", GetAutoScalingGroupName(t.Context(), "i-1234567890abcdef0"))
		// A second lookup, from any caller, reuses the failed load.
		assert.Equal(t, "", GetEKSClusterName(t.Context(), "i-1234567890abcdef0"))
	})
	// Retries belong to the SDK client, so this package calls DescribeTags
	// once and does not retry the error itself.
	mockClient.AssertNumberOfCalls(t, "DescribeTags", 1)
}

// TestLoadAllTags_SDKRetriesOnly runs a real SDK EC2 client against a local
// endpoint and counts HTTP requests. The client uses the SDK's standard
// retryer with its default attempts and retryable errors; only the backoff is
// zeroed to keep the test fast. The request counts must match the SDK's own
// attempts, with no extra attempts from this package.
//
// The client is built with ec2.New, so this covers the SDK's retry behavior,
// not the client that createDescribeTagsClient builds through cfg/aws. A
// Retryer or RetryMaxAttempts set in cfg/aws would change the production
// attempts without failing this test. The credential provider counts also
// exclude the extra Retrieve that CredentialsConfig.LoadConfig makes before the
// client exists.
func TestLoadAllTags_SDKRetriesOnly(t *testing.T) {
	const instanceID = "i-1234567890abcdef0"
	errorBody := func(code string) string {
		return `<Response><Errors><Error><Code>` + code + `</Code><Message>m</Message></Error></Errors><RequestID>r</RequestID></Response>`
	}
	const tagsBody = `<DescribeTagsResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>r</requestId><tagSet>` +
		`<item><resourceId>i-1234567890abcdef0</resourceId><resourceType>instance</resourceType><key>aws:autoscaling:groupName</key><value>my-asg</value></item>` +
		`</tagSet></DescribeTagsResponse>`
	type response struct {
		status int
		body   string
	}

	tests := []struct {
		name            string
		responses       []response // the last one repeats
		refused         bool       // nothing listens on the endpoint
		failCredentials error      // the credential provider always returns this error
		wantRequests    int
		wantCredCalls   int // checked only when failCredentials is set
		wantASG         string
	}{
		{
			// A permanent provider error (for example, no instance role) fails
			// before a request is sent and is not retried, so it leaves the
			// cache empty (and the placeholder UNKNOWN-ASG) until the agent
			// restarts.
			name:            "permanent credential provider failure is not retried",
			responses:       []response{{http.StatusOK, tagsBody}},
			failCredentials: errors.New("no EC2 IMDS role found"),
			wantRequests:    0,
			wantCredCalls:   1,
		},
		{
			// A timeout from the provider (for example, a slow IMDS role
			// fetch) is retried by the SDK.
			name:            "credential provider timeout is retried up to the SDK's max attempts",
			responses:       []response{{http.StatusOK, tagsBody}},
			failCredentials: context.DeadlineExceeded,
			wantRequests:    0,
			wantCredCalls:   retry.DefaultMaxAttempts,
		},
		{
			name:         "authorization error is not retried",
			responses:    []response{{http.StatusForbidden, errorBody("UnauthorizedOperation")}},
			wantRequests: 1,
		},
		{
			name:         "throttling is retried up to the SDK's max attempts",
			responses:    []response{{http.StatusServiceUnavailable, errorBody("RequestLimitExceeded")}},
			wantRequests: retry.DefaultMaxAttempts,
		},
		{
			name:         "server error is retried up to the SDK's max attempts",
			responses:    []response{{http.StatusInternalServerError, errorBody("InternalError")}},
			wantRequests: retry.DefaultMaxAttempts,
		},
		{
			name:         "connection refused is retried up to the SDK's max attempts",
			refused:      true,
			wantRequests: retry.DefaultMaxAttempts,
		},
		{
			name: "transient throttling recovers on the SDK's retry",
			responses: []response{
				{http.StatusServiceUnavailable, errorBody("RequestLimitExceeded")},
				{http.StatusOK, tagsBody},
			},
			wantRequests: 2,
			wantASG:      "my-asg",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				i := int(requests.Add(1)) - 1
				r := tt.responses[min(i, len(tt.responses)-1)]
				w.Header().Set("Content-Type", "text/xml")
				w.WriteHeader(r.status)
				_, _ = w.Write([]byte(r.body))
			}))
			endpoint := server.URL
			if tt.refused {
				server.Close()
			} else {
				defer server.Close()
			}

			var credCalls atomic.Int32
			var creds aws.CredentialsProvider = credentials.NewStaticCredentialsProvider("AKID", "SECRET", "")
			if tt.failCredentials != nil {
				creds = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
					credCalls.Add(1)
					return aws.Credentials{}, tt.failCredentials
				})
			}

			var attempts atomic.Int32 // HTTP attempts, including refused connections
			client := ec2.New(ec2.Options{
				Region:       "us-west-2",
				BaseEndpoint: aws.String(endpoint),
				Credentials:  creds,
				HTTPClient:   countingHTTPClient{next: http.DefaultClient, attempts: &attempts},
				Retryer: retry.NewStandard(func(o *retry.StandardOptions) {
					o.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
				}),
			})

			ResetTagsCache()
			SetEC2APIProviderForTesting(func() ec2.DescribeTagsAPIClient { return client })
			defer func() {
				ResetEC2APIProvider()
				ResetTagsCache()
			}()

			assert.Equal(t, tt.wantASG, GetAutoScalingGroupName(t.Context(), instanceID))
			assert.Equal(t, tt.wantRequests, int(attempts.Load()))
			if tt.failCredentials != nil {
				assert.Equal(t, tt.wantCredCalls, int(credCalls.Load()))
			}
		})
	}
}

// TestLoadAllTags_LaterPageFails checks that a failure on a later page leaves
// no tags in the cache, rather than the tags from the pages already read.
func TestLoadAllTags_LaterPageFails(t *testing.T) {
	const instanceID = "i-1234567890abcdef0"
	client := &MockEC2TagsClient{}
	client.On("DescribeTags", mock.Anything, mock.MatchedBy(func(in *ec2.DescribeTagsInput) bool { return in.NextToken == nil })).
		Return(&ec2.DescribeTagsOutput{
			Tags: []types.TagDescription{
				{Key: aws.String("aws:autoscaling:groupName"), Value: aws.String("my-asg")},
				{Key: aws.String("kubernetes.io/cluster/my-cluster"), Value: aws.String("owned")},
			},
			NextToken: aws.String("next-page-token"),
		}, nil).Once()
	client.On("DescribeTags", mock.Anything, mock.MatchedBy(func(in *ec2.DescribeTagsInput) bool { return in.NextToken != nil })).
		Return((*ec2.DescribeTagsOutput)(nil), errors.New("RequestLimitExceeded")).Once()

	ResetTagsCache()
	SetEC2APIProviderForTesting(func() ec2.DescribeTagsAPIClient { return client })
	defer func() {
		ResetEC2APIProvider()
		ResetTagsCache()
	}()

	assert.Equal(t, "", GetAutoScalingGroupName(t.Context(), instanceID))
	assert.Equal(t, "", GetEKSClusterName(t.Context(), instanceID))
	client.AssertNumberOfCalls(t, "DescribeTags", 2)
}

// countingHTTPClient counts every HTTP attempt, including ones that fail to
// connect.
type countingHTTPClient struct {
	next     *http.Client
	attempts *atomic.Int32
}

func (c countingHTTPClient) Do(r *http.Request) (*http.Response, error) {
	c.attempts.Add(1)
	return c.next.Do(r) //nolint:gosec // G704: test-only client; the SDK's requests go to a local httptest endpoint.
}

func TestLoadAllTagsWithPagination(t *testing.T) {
	// Reset cache before test
	ResetTagsCache()

	instanceID := "i-1234567890abcdef0"

	// Create a custom mock client that handles pagination
	paginatedClient := &MockEC2TagsClientWithPagination{}

	// Set the mock provider with our custom client
	SetEC2APIProviderForTesting(func() ec2.DescribeTagsAPIClient {
		return paginatedClient
	})

	defer func() {
		ResetEC2APIProvider()
		ResetTagsCache()
	}()

	// Test GetEKSClusterName to trigger loadAllTags and verify all tags were loaded
	clusterName := GetEKSClusterName(t.Context(), instanceID)
	assert.Equal(t, "my-cluster", clusterName)

	// Verify that both API calls were made (pagination worked)
	assert.Equal(t, 2, paginatedClient.callCount)
}

// MockEC2TagsClientWithPagination is a custom mock that handles pagination
type MockEC2TagsClientWithPagination struct {
	callCount int
}

func (m *MockEC2TagsClientWithPagination) DescribeTags(context.Context, *ec2.DescribeTagsInput, ...func(*ec2.Options)) (*ec2.DescribeTagsOutput, error) {
	m.callCount++

	if m.callCount == 1 {
		// First page of results
		return &ec2.DescribeTagsOutput{
			Tags: []types.TagDescription{
				{
					Key:   aws.String("Name"),
					Value: aws.String("test-instance"),
				},
				{
					Key:   aws.String("Environment"),
					Value: aws.String("production"),
				},
			},
			NextToken: aws.String("next-page-token"),
		}, nil
	}
	// Second page of results
	return &ec2.DescribeTagsOutput{
		Tags: []types.TagDescription{
			{
				Key:   aws.String("kubernetes.io/cluster/my-cluster"),
				Value: aws.String("owned"),
			},
			{
				Key:   aws.String("Team"),
				Value: aws.String("backend"),
			},
		},
		NextToken: nil, // No more pages
	}, nil
}
