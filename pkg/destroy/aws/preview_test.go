package aws

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/credentials"
	iamv2 "github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/resourcegroupstaggingapi"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"k8s.io/apimachinery/pkg/util/sets"
)

const (
	previewClusterID  = "my-cluster-abc12"
	previewRegion     = "us-east-1"
	previewFilterKey  = "kubernetes.io/cluster/" + previewClusterID
	previewAccount    = "123456789012"
	previewTagValue   = "owned"
	previewCreateDate = "2020-01-01T00:00:00Z"
	previewNoSuch     = "NoSuchEntity"
)

func TestPreviewResources_NoMutations(t *testing.T) {
	fake := newPreviewFake(t, previewFixture())
	defer fake.close()

	candidates, err := fake.uninstaller().PreviewResources(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, sets.New[string](previewFixture().arns()...), candidates)
	assert.Empty(t, fake.mutating)
	assert.NotEmpty(t, fake.calls)
}

func TestPreviewResources_EmptyScan(t *testing.T) {
	fake := newPreviewFake(t, previewData{})
	defer fake.close()

	candidates, err := fake.uninstaller().PreviewResources(context.Background())
	assert.NoError(t, err)
	assert.Empty(t, candidates)
	assert.Empty(t, fake.mutating)
}

func TestPreviewResources_PartialFailure(t *testing.T) {
	data := previewData{
		tagARNs: []string{
			ec2ARN("instance", "i-0abc123def456789"),
			ec2ARN("security-group", "sg-0abc123def456789"),
			ec2ARN("subnet", "subnet-0abc123def456789"),
		},
		listRolesErr: "AccessDenied",
	}
	fake := newPreviewFake(t, data)
	defer fake.close()

	uninstaller := fake.uninstaller()
	candidates, err := uninstaller.PreviewResources(context.Background())
	assert.Error(t, err)
	assert.Equal(t, sets.New[string](data.tagARNs...), candidates)
	assert.Contains(t, FormatPreview(uninstaller.ClusterID, uninstaller.Region, candidates, err), "Lookups:    INCOMPLETE — "+err.Error())
	assert.Contains(t, err.Error(), "AccessDenied")
	assert.Empty(t, fake.mutating)
}

func TestPreviewResources_EmptyFilters(t *testing.T) {
	logger := logrus.New()
	logger.SetOutput(io.Discard)
	uninstaller := &ClusterUninstaller{Logger: logger}

	candidates, err := uninstaller.PreviewResources(context.Background())
	assert.Nil(t, candidates)
	assert.EqualError(t, err, "you must specify at least one tag filter")
}

func TestPreviewLookupStatus_PreservesEveryLookupFailure(t *testing.T) {
	err := utilerrors.NewAggregate([]error{
		fmt.Errorf("failed to fetch resources by tag: AccessDenied"),
		fmt.Errorf("failed to list roles: AccessDenied"),
	})

	status := previewLookupStatus(err)
	assert.Contains(t, status, "failed to fetch resources by tag: AccessDenied")
	assert.Contains(t, status, "failed to list roles: AccessDenied")
}

func TestPreviewResources_SortedOutput(t *testing.T) {
	data := previewFixture()
	// Return tagged resources in reverse of the displayed order.
	data.tagARNs = []string{
		ec2ARN("vpc", "vpc-0abc123def456789"),
		ec2ARN("subnet", "subnet-0abc123def456789"),
		ec2ARN("security-group", "sg-0abc123def456789"),
		ec2ARN("instance", "i-0abc123def456789"),
		elbARN(),
	}
	fake := newPreviewFake(t, data)
	defer fake.close()

	uninstaller := fake.uninstaller()
	candidates, err := uninstaller.PreviewResources(context.Background())
	assert.NoError(t, err)

	output := FormatPreview(uninstaller.ClusterID, uninstaller.Region, candidates, err)
	lines := strings.Split(output, "\n")
	var got []string
	for _, line := range lines {
		if strings.HasPrefix(line, "ec2:") || strings.HasPrefix(line, "elasticloadbalancing:") || strings.HasPrefix(line, "iam:") {
			got = append(got, line)
		}
	}
	assert.Equal(t, []string{
		padded("ec2:instance") + "i-0abc123def456789",
		padded("ec2:security-group") + "sg-0abc123def456789",
		padded("ec2:subnet") + "subnet-0abc123def456789",
		padded("ec2:vpc") + "vpc-0abc123def456789",
		padded("elasticloadbalancing:lb") + elbARN(),
		padded("iam:role") + "my-cluster-abc12-master-role",
		padded("iam:user") + "my-cluster-abc12-cloud-creds",
	}, got)
	assert.Contains(t, output, "Cluster: "+previewClusterID)
	assert.Contains(t, output, "Region:  "+previewRegion)
	assert.Contains(t, output, "Candidates: 7")
	assert.Contains(t, output, "Lookups:    COMPLETE")
	assert.Empty(t, fake.mutating)
}

func padded(resourceType string) string {
	return resourceType + strings.Repeat(" ", previewTypeWidth-len(resourceType)) + " "
}

type previewIAM struct {
	name string
	arn  string
	tags map[string]string
}

type previewData struct {
	tagARNs      []string
	roles        []previewIAM
	users        []previewIAM
	listRolesErr string
}

func (d previewData) arns() []string {
	arns := append([]string{}, d.tagARNs...)
	for _, role := range d.roles {
		arns = append(arns, role.arn)
	}
	for _, user := range d.users {
		arns = append(arns, user.arn)
	}
	return arns
}

func previewFixture() previewData {
	return previewData{
		tagARNs: []string{
			ec2ARN("instance", "i-0abc123def456789"),
			ec2ARN("security-group", "sg-0abc123def456789"),
			ec2ARN("subnet", "subnet-0abc123def456789"),
			ec2ARN("vpc", "vpc-0abc123def456789"),
			elbARN(),
		},
		roles: []previewIAM{{
			name: "my-cluster-abc12-master-role",
			arn:  iamARN("role", "my-cluster-abc12-master-role"),
			tags: map[string]string{previewFilterKey: previewTagValue},
		}},
		users: []previewIAM{{
			name: "my-cluster-abc12-cloud-creds",
			arn:  iamARN("user", "my-cluster-abc12-cloud-creds"),
			tags: map[string]string{previewFilterKey: previewTagValue},
		}},
	}
}

func ec2ARN(resourceType, id string) string {
	return "arn:aws:ec2:" + previewRegion + ":" + previewAccount + ":" + resourceType + "/" + id
}

func iamARN(resourceType, name string) string {
	return "arn:aws:iam::" + previewAccount + ":" + resourceType + "/" + name
}

func elbARN() string {
	return "arn:aws:elasticloadbalancing:" + previewRegion + ":" + previewAccount + ":loadbalancer/app/my-lb/50dc6c495c0c9188"
}

type previewFake struct {
	t        *testing.T
	server   *httptest.Server
	data     previewData
	calls    []string
	mutating []string
}

func newPreviewFake(t *testing.T, data previewData) *previewFake {
	t.Helper()
	fake := &previewFake{t: t, data: data}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serve))
	return fake
}

func (f *previewFake) close() {
	previewTagClientFn = buildPreviewTagClients
	f.server.Close()
}

func (f *previewFake) uninstaller() *ClusterUninstaller {
	logger := logrus.New()
	logger.SetOutput(io.Discard)
	tagClient := f.tagClient()
	previewTagClientFn = func(context.Context, *ClusterUninstaller) ([]*resourcegroupstaggingapi.Client, error) {
		return []*resourcegroupstaggingapi.Client{tagClient}, nil
	}
	return &ClusterUninstaller{
		Filters:   []Filter{{previewFilterKey: previewTagValue}},
		Logger:    logger,
		Region:    previewRegion,
		ClusterID: previewClusterID,
		IAMClient: f.iamClient(),
	}
}

func (f *previewFake) iamClient() *iamv2.Client {
	return iamv2.New(iamv2.Options{
		Region:       previewRegion,
		Credentials:  credentials.NewStaticCredentialsProvider("AKID", "SECRET", ""),
		BaseEndpoint: aws.String(f.server.URL),
		HTTPClient:   f.server.Client(),
		Retryer:      retry.AddWithMaxAttempts(retry.NewStandard(), 1),
	})
}

func (f *previewFake) tagClient() *resourcegroupstaggingapi.Client {
	return resourcegroupstaggingapi.New(resourcegroupstaggingapi.Options{
		Region:       previewRegion,
		Credentials:  credentials.NewStaticCredentialsProvider("AKID", "SECRET", ""),
		BaseEndpoint: aws.String(f.server.URL),
		HTTPClient:   f.server.Client(),
		Retryer:      retry.AddWithMaxAttempts(retry.NewStandard(), 1),
	})
}

func (f *previewFake) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	assert.NoError(f.t, err)
	action := previewAction(r, body)
	f.calls = append(f.calls, action)
	if !previewReadOnly(action) {
		f.mutating = append(f.mutating, action)
		panic("mutating AWS call: " + action)
	}

	switch action {
	case "GetResources":
		f.writeTagResources(w)
	case "ListRoles":
		if f.data.listRolesErr != "" {
			writeIAMError(w, http.StatusForbidden, f.data.listRolesErr, f.data.listRolesErr)
			return
		}
		writeListRoles(w, f.data.roles)
	case "GetRole":
		f.writeGetRole(w)
	case "ListUsers":
		writeListUsers(w, f.data.users)
	case "GetUser":
		f.writeGetUser(w)
	case "GetInstanceProfile":
		writeIAMError(w, http.StatusNotFound, previewNoSuch, "Instance profile cannot be found.")
	default:
		panic("unexpected AWS call: " + action)
	}
}

func previewAction(r *http.Request, body []byte) string {
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		if i := strings.LastIndex(target, "."); i >= 0 {
			return target[i+1:]
		}
		return target
	}
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return ""
	}
	return values.Get("Action")
}

func previewReadOnly(action string) bool {
	switch action {
	case "GetResources", "ListRoles", "GetRole", "ListUsers", "GetUser", "GetInstanceProfile":
		return true
	default:
		return false
	}
}

func (f *previewFake) writeTagResources(w http.ResponseWriter) {
	parts := make([]string, 0, len(f.data.tagARNs))
	for _, resourceARN := range f.data.tagARNs {
		parts = append(parts, fmt.Sprintf(`{"ResourceARN":%q}`, resourceARN))
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	writeOrPanic(w, `{"ResourceTagMappingList":[`+strings.Join(parts, ",")+`]}`)
}

func writeListRoles(w http.ResponseWriter, roles []previewIAM) {
	members := make([]string, 0, len(roles))
	for _, role := range roles {
		members = append(members, fmt.Sprintf("<member><Path>/</Path><RoleName>%s</RoleName><RoleId>AROAEXAMPLE</RoleId><Arn>%s</Arn><CreateDate>%s</CreateDate></member>", role.name, role.arn, previewCreateDate))
	}
	writeIAMResult(w, "ListRoles", "<Roles>"+strings.Join(members, "")+"</Roles><IsTruncated>false</IsTruncated>")
}

func writeListUsers(w http.ResponseWriter, users []previewIAM) {
	members := make([]string, 0, len(users))
	for _, user := range users {
		members = append(members, fmt.Sprintf("<member><Path>/</Path><UserName>%s</UserName><UserId>AIDAEXAMPLE</UserId><Arn>%s</Arn><CreateDate>%s</CreateDate></member>", user.name, user.arn, previewCreateDate))
	}
	writeIAMResult(w, "ListUsers", "<Users>"+strings.Join(members, "")+"</Users><IsTruncated>false</IsTruncated>")
}

func (f *previewFake) writeGetRole(w http.ResponseWriter) {
	if len(f.data.roles) == 0 {
		writeIAMError(w, http.StatusNotFound, previewNoSuch, "Role cannot be found.")
		return
	}
	role := f.data.roles[0]
	writeIAMResult(w, "GetRole", "<Role>"+iamIdentityXML(role, "RoleName")+"</Role>")
}

func (f *previewFake) writeGetUser(w http.ResponseWriter) {
	if len(f.data.users) == 0 {
		writeIAMError(w, http.StatusNotFound, previewNoSuch, "User cannot be found.")
		return
	}
	user := f.data.users[0]
	writeIAMResult(w, "GetUser", "<User>"+iamIdentityXML(user, "UserName")+"</User>")
}

func iamIdentityXML(identity previewIAM, nameElement string) string {
	tags := make([]string, 0, len(identity.tags))
	for key, value := range identity.tags {
		tags = append(tags, fmt.Sprintf("<member><Key>%s</Key><Value>%s</Value></member>", key, value))
	}
	return fmt.Sprintf("<Path>/</Path><%s>%s</%s><Arn>%s</Arn><CreateDate>%s</CreateDate><Tags>%s</Tags>",
		nameElement, identity.name, nameElement, identity.arn, previewCreateDate, strings.Join(tags, ""))
}

func writeIAMResult(w http.ResponseWriter, action, result string) {
	w.Header().Set("Content-Type", "text/xml")
	writeOrPanic(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<`+action+`Response xmlns="https://iam.amazonaws.com/doc/2010-05-08/">`+
		`<`+action+`Result>`+result+`</`+action+`Result>`+
		`<ResponseMetadata><RequestId>req-preview</RequestId></ResponseMetadata>`+
		`</`+action+`Response>`)
}

func writeIAMError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(status)
	writeOrPanic(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<ErrorResponse><Error><Type>Sender</Type><Code>`+code+`</Code><Message>`+message+`</Message></Error>`+
		`<RequestId>req-preview</RequestId></ErrorResponse>`)
}

func writeOrPanic(w http.ResponseWriter, payload string) {
	// Fixture XML/JSON for the AWS test double, not a browser-facing response.
	if _, err := io.WriteString(w, payload); err != nil { //nolint:gosec // G705: payload is canned test data
		panic(err)
	}
}
