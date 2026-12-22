// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package tagutil

import (
	"context"
	"log"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	configaws "github.com/aws/amazon-cloudwatch-agent/cfg/aws"
	"github.com/aws/amazon-cloudwatch-agent/translator/util/ec2util"
)

const (
	EKSClusterNameTagKeyPrefix = "kubernetes.io/cluster/"
	autoScalingGroupNameTag    = "aws:autoscaling:groupName"
	HighResolutionTagKey       = "aws:StorageResolution"
	AggregationIntervalTagKey  = "aws:AggregationInterval"
)

// TagsCache holds the cached tags for an instance
type TagsCache struct {
	instanceID string
	tags       map[string]string
	once       sync.Once
}

var tagsCache *TagsCache
var cacheOnce sync.Once

func getTagsCache(instanceID string) *TagsCache {
	cacheOnce.Do(func() {
		tagsCache = &TagsCache{
			instanceID: instanceID,
			tags:       make(map[string]string),
		}
	})
	return tagsCache
}

var ec2ClientFactory = createDescribeTagsClient

// createDescribeTagsClient builds the EC2 client used for the tag lookup.
//
// Retries are left to the SDK's standard retryer (3 attempts by default,
// configurable with AWS_MAX_ATTEMPTS or max_attempts). It retries throttling,
// 5xx and connection errors and does not retry authorization errors such as
// UnauthorizedOperation. Do not wrap the calls in another retry loop: each
// outer attempt runs the SDK's attempts again, so a denied or unreachable
// endpoint multiplies the requests and the time translation is blocked.
func createDescribeTagsClient(ctx context.Context) (ec2.DescribeTagsAPIClient, error) {
	region := ec2util.GetEC2UtilSingleton().Region
	if region == "" {
		return nil, nil
	}

	cfg := configaws.CredentialsConfig{
		Region: region,
	}
	awsCfg, err := cfg.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}

	return ec2.NewFromConfig(awsCfg), nil
}

// loadAllTags loads all tags for the instance once per process. The tags are
// published only when every page succeeds. If any DescribeTags call fails
// after the SDK's retries, the cache stays empty and the lookup is not
// repeated. The SDK does not retry some errors, such as a permanent credential
// provider failure (for example, no instance role) or a DNS "no such host";
// those also leave the cache empty.
func (tc *TagsCache) loadAllTags(ctx context.Context) {
	tc.once.Do(func() {
		ec2Client, err := ec2ClientFactory(ctx)
		if err != nil {
			log.Printf("E! loadAllTags: Failed to create EC2 client: %v", err)
			return
		}
		if ec2Client == nil {
			log.Printf("W! loadAllTags: No region available for instance %s", tc.instanceID)
			return
		}

		tagFilters := []types.Filter{
			{
				Name:   aws.String("resource-type"),
				Values: []string{"instance"},
			},
			{
				Name:   aws.String("resource-id"),
				Values: []string{tc.instanceID},
			},
		}

		input := &ec2.DescribeTagsInput{
			Filters: tagFilters,
		}

		// Collect every page before publishing, so a failure on a later page
		// does not leave a partial set of tags in the cache.
		tags := make(map[string]string)
		paginator := ec2.NewDescribeTagsPaginator(ec2Client, input)
		for paginator.HasMorePages() {
			result, err := paginator.NextPage(ctx)
			if err != nil {
				log.Printf("E! loadAllTags: DescribeTags failed: %v", err)
				return
			}
			for _, tag := range result.Tags {
				tags[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
			}
		}
		tc.tags = tags

		log.Printf("D! loadAllTags: Loaded %d tags", len(tags))
	})
}

// GetAutoScalingGroupName gets the AutoScaling Group name for an instance
func GetAutoScalingGroupName(ctx context.Context, instanceID string) string {
	if instanceID == "" {
		return ""
	}

	tc := getTagsCache(instanceID)
	tc.loadAllTags(ctx)

	return tc.tags[autoScalingGroupNameTag]
}

// GetEKSClusterName gets the EKS cluster name for an instance
func GetEKSClusterName(ctx context.Context, instanceID string) string {
	if instanceID == "" {
		return ""
	}

	tc := getTagsCache(instanceID)
	tc.loadAllTags(ctx)

	// Look for kubernetes.io/cluster/<cluster-name> tags with value "owned"
	for key, value := range tc.tags {
		if strings.HasPrefix(key, EKSClusterNameTagKeyPrefix) && value == "owned" {
			return key[len(EKSClusterNameTagKeyPrefix):]
		}
	}

	return ""
}

// AddHighResolutionTag adds the high resolution tag to the provided tags map
func AddHighResolutionTag(tags interface{}) {
	tagMap := tags.(map[string]interface{})
	tagMap[HighResolutionTagKey] = "true"
}

// FilterReservedKeys filters out reserved tag keys from the input
func FilterReservedKeys(input any) any {
	result := map[string]any{}
	for k, v := range input.(map[string]interface{}) {
		if k != HighResolutionTagKey && k != AggregationIntervalTagKey {
			result[k] = v
		}
	}
	return result
}

// Test functions
func SetEC2APIProviderForTesting(provider func() ec2.DescribeTagsAPIClient) {
	ec2ClientFactory = func(context.Context) (ec2.DescribeTagsAPIClient, error) {
		return provider(), nil
	}
}

func ResetEC2APIProvider() {
	ec2ClientFactory = createDescribeTagsClient
}

func ResetTagsCache() {
	cacheOnce = sync.Once{}
	tagsCache = nil
}
