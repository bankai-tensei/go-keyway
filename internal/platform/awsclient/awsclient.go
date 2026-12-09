// Package awsclient builds AWS SDK clients from internal/platform/config.
// It is the one place that loads the AWS SDK configuration (LoadConfig;
// internal/platform/pgpool uses it too, for DSQL tokens); each service gets
// one constructor here (NewDynamo, NewSQS).
//
// Build clients once per process (in cmd/* → internal/app, outside the
// Lambda handler) and pass them down; never create them per request.
package awsclient

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/ddb"
)

// LoadConfig loads the shared SDK configuration (region and credentials
// from the standard chain: environment, shared config, Lambda role).
func LoadConfig(ctx context.Context) (aws.Config, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return aws.Config{}, fmt.Errorf("awsclient: load AWS config: %w", err)
	}
	return cfg, nil
}

// Settings for DynamoDB Local. It accepts any region and credentials;
// fixed dummy values guarantee a local client never signs with real ones.
const (
	localRegion = "us-east-1"
	localKey    = "local"
	localSecret = "local"
)

// NewDynamo returns the DynamoDB handle the generated table code takes.
// With cfg.Local() it talks to DynamoDB Local at cfg.Endpoint with dummy
// credentials; otherwise to AWS with awsCfg's region and credentials.
func NewDynamo(awsCfg aws.Config, cfg config.Dynamo) ddb.DB {
	client := dynamodb.NewFromConfig(awsCfg, func(o *dynamodb.Options) {
		if cfg.Local() {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
			o.Region = localRegion
			o.Credentials = credentials.NewStaticCredentialsProvider(localKey, localSecret, "")
		}
	})
	return ddb.DB{API: client, Prefix: cfg.TablePrefix, Local: cfg.Local()}
}

// NewSQS returns an SQS client for awsCfg's region and credentials. There
// is no local SQS: locally, jobs run inline (config.JobModeInline) and this
// client is not built.
func NewSQS(awsCfg aws.Config) *sqs.Client {
	return sqs.NewFromConfig(awsCfg)
}
