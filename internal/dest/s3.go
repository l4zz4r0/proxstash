package dest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"proxstash/internal/i18n"
	"proxstash/internal/model"
)

// S3 speaks the subset of the S3 protocol needed here, with signature v4 and
// path-style addresses, which every compatible service accepts.
type S3 struct {
	base                   *url.URL
	bucket, prefix, region string
	access, secret         string
	hc                     *http.Client
	partSize               int64
}

func newS3(d *model.Dest) (*S3, error) {
	e := strings.TrimSuffix(strings.TrimSpace(d.Endpoint), "/")
	region := d.Region
	if region == "" {
		region = "us-east-1"
	}
	if e == "" {
		e = "https://s3." + region + ".amazonaws.com"
	}
	if !strings.Contains(e, "://") {
		e = "https://" + e
	}
	u, err := url.Parse(e)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, i18n.New("invalid S3 address")
	}
	if d.Bucket == "" || strings.Contains(d.Bucket, "/") {
		return nil, i18n.New("bucket name missing or invalid")
	}
	p := strings.Trim(d.Path, "/")
	if p != "" {
		p += "/"
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 5 * time.Minute
	return &S3{base: u, bucket: d.Bucket, prefix: p, region: region, access: d.AccessKey, secret: d.SecretKey,
		hc: &http.Client{Transport: tr}, partSize: 32 << 20}, nil
}

func esc(s string, slash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~", c) >= 0 || c == '/' && !slash {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func mac(k []byte, s string) []byte {
	h := hmac.New(sha256.New, k)
	h.Write([]byte(s))
	return h.Sum(nil)
}

func (s *S3) do(ctx context.Context, method, key string, q map[string]string, body io.Reader, size int64, sum string) (*http.Response, error) {
	if sum == "" {
		sum = hex.EncodeToString(sha256.New().Sum(nil))
	}
	p := s.base.EscapedPath() + "/" + esc(s.bucket, true)
	if key != "" {
		p += "/" + esc(key, false)
	}
	var ks []string
	for k := range q {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var qs []string
	for _, k := range ks {
		qs = append(qs, esc(k, true)+"="+esc(q[k], true))
	}
	query := strings.Join(qs, "&")
	raw := s.base.Scheme + "://" + s.base.Host + p
	if query != "" {
		raw += "?" + query
	}
	r, err := http.NewRequestWithContext(ctx, method, raw, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		r.ContentLength = size
	}
	now := time.Now().UTC()
	date, day := now.Format("20060102T150405Z"), now.Format("20060102")
	r.Header.Set("x-amz-date", date)
	r.Header.Set("x-amz-content-sha256", sum)
	const signed = "host;x-amz-content-sha256;x-amz-date"
	canon := strings.Join([]string{method, p, query, "host:" + r.URL.Host + "\nx-amz-content-sha256:" + sum + "\nx-amz-date:" + date + "\n", signed, sum}, "\n")
	ch := sha256.Sum256([]byte(canon))
	scope := day + "/" + s.region + "/s3/aws4_request"
	k := mac(mac(mac(mac([]byte("AWS4"+s.secret), day), s.region), "s3"), "aws4_request")
	sig := hex.EncodeToString(mac(k, "AWS4-HMAC-SHA256\n"+date+"\n"+scope+"\n"+hex.EncodeToString(ch[:])))
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.access+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
	resp, err := s.hc.Do(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		var x struct{ Code, Message string }
		_ = xml.Unmarshal(b, &x)
		if resp.StatusCode == 404 && key != "" && x.Code != "NoSuchBucket" {
			return nil, os.ErrNotExist
		}
		return nil, i18n.Errorf("S3 answered %d %s %s", resp.StatusCode, x.Code, x.Message)
	}
	return resp, nil
}

// send uploads a section of a file, retrying transient failures.
func (s *S3) send(ctx context.Context, key string, q map[string]string, f *os.File, off, n int64, progress func(int64)) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, off, n)); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	var last error
	for try := 0; try < 4; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Duration(try*try) * time.Second):
			}
		}
		resp, err := s.do(ctx, "PUT", key, q, io.NewSectionReader(f, off, n), n, sum)
		if err == nil {
			resp.Body.Close()
			if progress != nil {
				progress(n)
			}
			return resp.Header.Get("ETag"), nil
		}
		last = err
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	return "", last
}

func (s *S3) Put(ctx context.Context, name, local string, progress func(int64)) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	key, size := s.prefix+name, st.Size()
	if size <= s.partSize {
		_, err := s.send(ctx, key, nil, f, 0, size, progress)
		return err
	}
	part := s.partSize
	for size/part >= 9000 {
		part *= 2
	}
	resp, err := s.do(ctx, "POST", key, map[string]string{"uploads": ""}, nil, 0, "")
	if err != nil {
		return err
	}
	var init struct{ UploadId string }
	err = xml.NewDecoder(resp.Body).Decode(&init)
	resp.Body.Close()
	if err != nil || init.UploadId == "" {
		return i18n.New("S3 did not start the multipart upload")
	}
	fail := func(err error) error {
		// Use a fresh context: ctx may be the reason for the failure.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		if r, e := s.do(c, "DELETE", key, map[string]string{"uploadId": init.UploadId}, nil, 0, ""); e == nil {
			r.Body.Close()
		}
		return err
	}
	type cpart struct {
		PartNumber int
		ETag       string
	}
	var done struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Part    []cpart
	}
	for off, n := int64(0), 1; off < size; off, n = off+part, n+1 {
		tag, err := s.send(ctx, key, map[string]string{"partNumber": fmt.Sprint(n), "uploadId": init.UploadId}, f, off, min(part, size-off), progress)
		if err != nil {
			return fail(err)
		}
		done.Part = append(done.Part, cpart{n, tag})
	}
	b, err := xml.Marshal(done)
	if err != nil {
		return fail(err)
	}
	h := sha256.Sum256(b)
	resp, err = s.do(ctx, "POST", key, map[string]string{"uploadId": init.UploadId}, bytes.NewReader(b), int64(len(b)), hex.EncodeToString(h[:]))
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	// S3 can report a failure inside a 200 response.
	rb, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
	if err != nil {
		return err
	}
	if bytes.Contains(rb, []byte("<Error>")) {
		return fail(i18n.New("S3 did not complete the upload"))
	}
	return nil
}

func (s *S3) Open(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	r, err := s.do(ctx, "GET", s.prefix+name, nil, nil, 0, "")
	if err != nil {
		return nil, 0, err
	}
	return r.Body, r.ContentLength, nil
}

func (s *S3) List(ctx context.Context) ([]Item, error) {
	var out []Item
	tok := ""
	for {
		q := map[string]string{"list-type": "2", "prefix": s.prefix}
		if tok != "" {
			q["continuation-token"] = tok
		}
		r, err := s.do(ctx, "GET", "", q, nil, 0, "")
		if err != nil {
			return nil, err
		}
		var l struct {
			Contents []struct {
				Key          string
				Size         int64
				LastModified time.Time
			}
			IsTruncated           bool
			NextContinuationToken string
		}
		err = xml.NewDecoder(r.Body).Decode(&l)
		r.Body.Close()
		if err != nil {
			return nil, err
		}
		for _, c := range l.Contents {
			out = append(out, Item{strings.TrimPrefix(c.Key, s.prefix), c.Size, c.LastModified})
		}
		if !l.IsTruncated || l.NextContinuationToken == "" {
			return out, nil
		}
		tok = l.NextContinuationToken
	}
}

func (s *S3) Delete(ctx context.Context, name string) error {
	r, err := s.do(ctx, "DELETE", s.prefix+name, nil, nil, 0, "")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return r.Body.Close()
}

func (s *S3) Check(ctx context.Context, _ bool) error {
	h := sha256.Sum256([]byte("ok"))
	r, err := s.do(ctx, "PUT", s.prefix+probe, nil, strings.NewReader("ok"), 2, hex.EncodeToString(h[:]))
	if err != nil {
		return err
	}
	r.Body.Close()
	if _, err := s.List(ctx); err != nil {
		return err
	}
	return s.Delete(ctx, probe)
}

func (s *S3) Close() error { s.hc.CloseIdleConnections(); return nil }
