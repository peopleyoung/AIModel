package assetstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// S3Config is independent of the attachment storage configuration. The bucket
// must be private; bucket policy, retention and backup checks are deployment
// prerequisites. No method returns a public URL or grants a public-read ACL.
type S3Config struct {
	Bucket            string
	Region            string
	Endpoint          string
	UsePathStyle      bool
	AllowInsecureHTTP bool
	AccessKeyID       string
	SecretAccessKey   string
	SessionToken      string
	HTTPClient        *http.Client
}

type s3Backend struct {
	client *s3.Client
	bucket string
}

func NewS3(ctx context.Context, cfg S3Config) (*Store, error) {
	if cfg.Bucket == "" || cfg.Bucket != strings.TrimSpace(cfg.Bucket) || strings.ContainsAny(cfg.Bucket, "/\\:\x00\r\n") || strings.Contains(cfg.Bucket, "amazonaws.com") || cfg.Region == "" || (cfg.AccessKeyID == "") != (cfg.SecretAccessKey == "") || (cfg.SessionToken != "" && cfg.AccessKeyID == "") {
		return nil, ErrInvalid
	}
	var endpoint *string
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(cfg.AllowInsecureHTTP && u.Scheme == "http")) {
			return nil, ErrInvalid
		}
		endpoint = aws.String(strings.TrimRight(cfg.Endpoint, "/"))
	}
	options := []func(*config.LoadOptions) error{config.WithRegion(cfg.Region)}
	if cfg.AccessKeyID != "" {
		options = append(options, config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, cfg.SessionToken)))
	}
	awsCfg, err := config.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("asset S3 configuration: %w", err)
	}
	// Construct S3 options explicitly: AWS_ENDPOINT_URL and attachment/CDN
	// settings must not redirect this independently configured asset store.
	clientOptions := s3.Options{
		Region: cfg.Region, Credentials: awsCfg.Credentials, BaseEndpoint: endpoint,
		UsePathStyle: cfg.UsePathStyle, RetryMaxAttempts: 1,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}
	if cfg.HTTPClient != nil {
		clientOptions.HTTPClient = cfg.HTTPClient
	}
	client := s3.New(clientOptions)
	return &Store{id: identity("s3", cfg.Endpoint, cfg.Bucket, cfg.Region), b: &s3Backend{client: client, bucket: cfg.Bucket}}, nil
}

func (b *s3Backend) start(ctx context.Context, key string) (string, error) {
	out, err := b.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: aws.String(b.bucket), Key: aws.String(key),
		CacheControl: aws.String("private, no-store"), ContentType: aws.String("application/octet-stream"),
	})
	if err != nil {
		return "", err
	}
	if out.UploadId == nil || *out.UploadId == "" {
		return "", ErrIntegrity
	}
	return *out.UploadId, nil
}

func (b *s3Backend) walkUploads(ctx context.Context, key string, visit func(string) error) error {
	pages := s3.NewListMultipartUploadsPaginator(b.client, &s3.ListMultipartUploadsInput{
		Bucket: aws.String(b.bucket), Prefix: aws.String(key), MaxUploads: aws.Int32(1000),
	})
	var previousKey, previousID string
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		if aws.ToBool(page.IsTruncated) {
			keyMarker, idMarker := aws.ToString(page.NextKeyMarker), aws.ToString(page.NextUploadIdMarker)
			if keyMarker == "" || (keyMarker == previousKey && idMarker == previousID) {
				return ErrIntegrity
			}
			previousKey, previousID = keyMarker, idMarker
		}
		for _, u := range page.Uploads {
			if aws.ToString(u.Key) != key {
				continue
			}
			if err = visit(aws.ToString(u.UploadId)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *s3Backend) put(ctx context.Context, u Upload, part Part, body io.Reader) (string, error) {
	out, err := b.client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: aws.String(b.bucket), Key: aws.String(u.Key), UploadId: aws.String(u.ID),
		PartNumber: aws.Int32(part.Number), ContentLength: aws.Int64(part.Size), Body: body,
	}, func(options *s3.Options) {
		// Streams cannot be rewound for payload hashing or retry. Individual
		// parts are explicitly retried by the durable application protocol.
		options.APIOptions = append(options.APIOptions, v4.SwapComputePayloadSHA256ForUnsignedPayloadMiddleware)
	})
	if err != nil {
		return "", err
	}
	return aws.ToString(out.ETag), nil
}

func (b *s3Backend) complete(ctx context.Context, u Upload, parts []Part) error {
	completed := make([]types.CompletedPart, 0, len(parts))
	for _, p := range parts {
		completed = append(completed, types.CompletedPart{PartNumber: aws.Int32(p.Number), ETag: aws.String(p.ETag)})
	}
	_, err := b.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: aws.String(b.bucket), Key: aws.String(u.Key), UploadId: aws.String(u.ID),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: completed}, IfNoneMatch: aws.String("*"),
	})
	return err
}

func (b *s3Backend) abort(ctx context.Context, u Upload) error {
	_, err := b.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket: aws.String(b.bucket), Key: aws.String(u.Key), UploadId: aws.String(u.ID),
	})
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchUpload" {
		return nil
	}
	return err
}

func (b *s3Backend) open(ctx context.Context, key string, span *ByteRange) (io.ReadCloser, error) {
	input := &s3.GetObjectInput{Bucket: aws.String(b.bucket), Key: aws.String(key)}
	if span != nil {
		input.Range = aws.String(fmt.Sprintf("bytes=%d-%d", span.Offset, span.Offset+span.Length-1))
	}
	out, err := b.client.GetObject(ctx, input)
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && (apiErr.ErrorCode() == "NoSuchKey" || apiErr.ErrorCode() == "NotFound") {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if span != nil {
		// Do not return an entire object if a provider ignores Range. This
		// also detects a truncated or incorrectly scoped partial response.
		wantPrefix := fmt.Sprintf("bytes %d-%d/", span.Offset, span.Offset+span.Length-1)
		if out.ContentRange == nil || !strings.HasPrefix(*out.ContentRange, wantPrefix) || out.ContentLength == nil || *out.ContentLength != span.Length {
			_ = out.Body.Close()
			return nil, ErrIntegrity
		}
	}
	return out.Body, nil
}

func (b *s3Backend) remove(ctx context.Context, key string) error {
	_, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(b.bucket), Key: aws.String(key)})
	return err
}

func (b *s3Backend) close() error { return nil }
