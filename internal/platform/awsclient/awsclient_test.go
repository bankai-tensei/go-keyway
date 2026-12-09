package awsclient

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/bankai-tensei/go-keyway/internal/platform/config"
)

func TestNewDynamo(t *testing.T) {
	awsCfg := aws.Config{Region: "ap-northeast-1"}

	t.Run("local", func(t *testing.T) {
		db := NewDynamo(awsCfg, config.Dynamo{TablePrefix: "p", Endpoint: "http://localhost:28000"})
		if !db.Local || db.Prefix != "p" || db.Table("bookmarks") != "p-bookmarks" {
			t.Fatalf("got Local=%v Prefix=%q Table=%q", db.Local, db.Prefix, db.Table("bookmarks"))
		}
		o := db.API.(*dynamodb.Client).Options()
		if aws.ToString(o.BaseEndpoint) != "http://localhost:28000" || o.Region != localRegion {
			t.Errorf("BaseEndpoint=%q Region=%q", aws.ToString(o.BaseEndpoint), o.Region)
		}
		creds, err := o.Credentials.Retrieve(t.Context())
		if err != nil || creds.AccessKeyID != localKey {
			t.Errorf("credentials = %q, %v; want the dummy local key", creds.AccessKeyID, err)
		}
	})

	t.Run("aws", func(t *testing.T) {
		db := NewDynamo(awsCfg, config.Dynamo{TablePrefix: "go-keyway-dev"})
		if db.Local {
			t.Fatal("Local = true for an AWS config")
		}
		o := db.API.(*dynamodb.Client).Options()
		if o.BaseEndpoint != nil || o.Region != "ap-northeast-1" {
			t.Errorf("BaseEndpoint=%v Region=%q; want SDK defaults", o.BaseEndpoint, o.Region)
		}
	})
}
