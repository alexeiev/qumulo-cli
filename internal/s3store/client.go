// Package s3store connects to the Qumulo endpoint using the S3 protocol.
package s3store

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func ValidateEndpoint(value string) error {
	endpoint, err := url.Parse(value)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		(endpoint.Path != "" && endpoint.Path != "/") || endpoint.RawQuery != "" || endpoint.ForceQuery ||
		strings.Contains(value, "#") {
		return fmt.Errorf("QQ_S3_ENDPOINT deve ser um endereço HTTPS como https://servidor:9000")
	}
	return nil
}

// New uses the default Go HTTPS transport, which validates server certificates
// against the platform trust store. Redirects are rejected for signed requests.
func New(endpoint, region, id, secret string) *s3.Client {
	return s3.New(s3.Options{
		BaseEndpoint:               aws.String(strings.TrimSuffix(endpoint, "/")),
		Region:                     region,
		Credentials:                credentials.NewStaticCredentialsProvider(id, secret, ""),
		UsePathStyle:               true,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	})
}
