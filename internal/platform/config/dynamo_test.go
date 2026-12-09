package config

import (
	"strings"
	"testing"
	"time"
)

func TestDynamo(t *testing.T) {
	const lambda = "127.0.0.1:9001"
	tests := []struct {
		name    string
		env     map[string]string
		want    DynamoTest
		wantErr []string
	}{
		{
			name: "local by default, port from DYNAMO_PORT default",
			env:  map[string]string{},
			want: DynamoTest{Dynamo: Dynamo{TablePrefix: "go-keyway-local-contracttest", Endpoint: "http://localhost:8000"}},
		},
		{
			name: "local port follows DYNAMO_PORT",
			env:  map[string]string{"DYNAMO_PORT": "28000", "TABLE_PREFIX": "x"},
			want: DynamoTest{Dynamo: Dynamo{TablePrefix: "x-contracttest", Endpoint: "http://localhost:28000"}},
		},
		{
			name: "explicit local endpoint wins over DYNAMO_PORT",
			env:  map[string]string{"DYNAMO_ENDPOINT": "http://dynamodb:8000/", "DYNAMO_PORT": "28000"},
			want: DynamoTest{Dynamo: Dynamo{TablePrefix: "go-keyway-local-contracttest", Endpoint: "http://dynamodb:8000"}},
		},
		{
			name: "AWS from a laptop must be explicit and needs a prefix",
			env:  map[string]string{"DYNAMO_ENDPOINT": "aws", "TABLE_PREFIX": "go-keyway-dev"},
			want: DynamoTest{Dynamo: Dynamo{TablePrefix: "go-keyway-dev"}, ListSettle: 10 * time.Second},
		},
		{
			name:    "AWS without a prefix",
			env:     map[string]string{"DYNAMO_ENDPOINT": "aws"},
			wantErr: []string{"TABLE_PREFIX: is required"},
		},
		{
			name: "Lambda always uses AWS",
			env:  map[string]string{"AWS_LAMBDA_RUNTIME_API": lambda, "TABLE_PREFIX": "go-keyway-prod", "DYNAMO_PORT": "8000"},
			want: DynamoTest{Dynamo: Dynamo{TablePrefix: "go-keyway-prod"}, ListSettle: 10 * time.Second},
		},
		{
			name:    "Lambda rejects a local endpoint",
			env:     map[string]string{"AWS_LAMBDA_RUNTIME_API": lambda, "TABLE_PREFIX": "p", "DYNAMO_ENDPOINT": "http://localhost:8000"},
			wantErr: []string{"DYNAMO_ENDPOINT", "Lambda always uses AWS"},
		},
		{
			name:    "Lambda requires TABLE_PREFIX",
			env:     map[string]string{"AWS_LAMBDA_RUNTIME_API": lambda},
			wantErr: []string{"TABLE_PREFIX: is required"},
		},
		{
			name:    "an AWS URL is not a local endpoint",
			env:     map[string]string{"DYNAMO_ENDPOINT": "https://dynamodb.ap-northeast-1.amazonaws.com"},
			wantErr: []string{"is an AWS endpoint; set DYNAMO_ENDPOINT=aws"},
		},
		{
			name:    "bad values are all reported",
			env:     map[string]string{"DYNAMO_ENDPOINT": "localhost:8000", "TABLE_PREFIX": "bad prefix", "DYNAMO_TEST_LIST_SETTLE": "soon"},
			wantErr: []string{"DYNAMO_ENDPOINT", "TABLE_PREFIX", "DYNAMO_TEST_LIST_SETTLE"},
		},
		{
			name: "list settle override",
			env:  map[string]string{"DYNAMO_TEST_LIST_SETTLE": "250ms"},
			want: DynamoTest{Dynamo: Dynamo{TablePrefix: "go-keyway-local-contracttest", Endpoint: "http://localhost:8000"}, ListSettle: 250 * time.Millisecond},
		},
		{
			name: "local test tables are named after the compose project",
			env:  map[string]string{"COMPOSE_PROJECT_NAME": "My.App-2"},
			want: DynamoTest{Dynamo: Dynamo{TablePrefix: "go-keyway-local-contracttest_my_app_2", Endpoint: "http://localhost:8000"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadDynamoTest(mapLookup(tt.env), "")
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("want error, got %+v", got)
				}
				for _, s := range tt.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not contain %q", err, s)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
			if got.Local() != (got.Endpoint != "") {
				t.Errorf("Local() = %v with Endpoint %q", got.Local(), got.Endpoint)
			}
		})
	}
}

func TestLoadDynamoTestDefaultProject(t *testing.T) {
	got, err := loadDynamoTest(mapLookup(nil), "trial-app")
	if err != nil {
		t.Fatal(err)
	}
	if want := "go-keyway-local-contracttest_trial_app"; got.TablePrefix != want {
		t.Errorf("TablePrefix = %q, want %q (the checkout directory's name when COMPOSE_PROJECT_NAME is unset)", got.TablePrefix, want)
	}
}
