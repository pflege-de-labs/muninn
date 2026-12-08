package remote

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/pflege-de-labs/muninn/internal/remote/remotetest"
)

func TestS3(t *testing.T) {
	endpoint := os.Getenv("MUNIN_TEST_S3_ENDPOINT")
	bucket := os.Getenv("MUNIN_TEST_S3_BUCKET")
	if bucket == "" {
		bucket = "muninn-test"
	}
	fake := endpoint == ""
	if fake {
		endpoint = remotetest.FakeS3(t, bucket)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cfg := S3Config{Region: "us-east-1", Endpoint: endpoint, PathStyle: true}
	raw, err := newS3Store(ctx, bucket, "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &bucket}); err != nil && !fake {
		var own *types.BucketAlreadyOwnedByYou
		if !errors.As(err, &own) {
			t.Fatal(err)
		}
	}
	// unique prefix so reruns against a persistent bucket start clean
	s, err := Open(ctx, "s3://"+bucket+"/run-"+time.Now().Format("150405.000000"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	remotetest.Run(t, s)
}
