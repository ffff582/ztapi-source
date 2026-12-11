package router

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

type offlineImageReference struct {
	field, mime string
	data        []byte
	size        int64
}

type offlineImagePadding struct{}

func (offlineImagePadding) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func offlineImageEditRequest(t *testing.T, alias, key, n string, references []offlineImageReference) *http.Request {
	t.Helper()
	r, w := io.Pipe()
	form := multipart.NewWriter(w)
	go func() {
		err := func() error {
			for field, value := range map[string]string{"model": alias, "prompt": "a neutral fixture", "n": n} {
				if err := form.WriteField(field, value); err != nil {
					return err
				}
			}
			for _, ref := range references {
				part, err := form.CreateFormFile(ref.field, "client.bin")
				if err != nil {
					return err
				}
				if _, err := part.Write(ref.data); err != nil {
					return err
				}
				if ref.size > int64(len(ref.data)) {
					if _, err := io.CopyN(part, offlineImagePadding{}, ref.size-int64(len(ref.data))); err != nil {
						return err
					}
				}
			}
			return form.Close()
		}()
		_ = w.CloseWithError(err)
	}()
	t.Cleanup(func() { _ = r.Close() })
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", r)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+key)
	return req
}

func TestZTAPIYunxinImageMultiRefOfflineBilling(t *testing.T) {
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_HOSTED_SEARCH_ENABLED", "0")
	bodyLimit := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 128
	t.Cleanup(func() { constant.MaxRequestBodyMB = bodyLimit })
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	disk := common.GetDiskCacheConfig()
	testDisk := disk
	testDisk.Path = temp
	common.SetDiskCacheConfig(testDisk)
	t.Cleanup(func() { common.SetDiskCacheConfig(disk) })
	assertClean := func(t *testing.T) {
		t.Helper()
		entries, err := os.ReadDir(common.GetDiskCacheDir())
		require.NoError(t, err)
		require.Empty(t, entries, "raw request spools must be removed")
		refs, err := os.ReadDir(temp)
		require.NoError(t, err)
		require.Len(t, refs, 1, "parsed multipart references must be removed")
	}
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	service.InitTokenEncoders()
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	const base = "https://ai.yunxinapi.com/hub"
	const source = "gpt-image-2"
	const alias = "zt-gp-image-2"
	const reserved = int64(362719)
	db, engine, user, _, key := partialImageRouterFixture(t, "https://fixture.invalid")
	channel := model.Channel{Id: 2, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "yunxin-image-fixture",
		Key: "synthetic-not-a-provider-key", BaseURL: common.GetPointer(base), Models: source, Group: "default"}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: 2, Enabled: true}).Error)
	price, err := model.BuildZTAPIYunxinImagePriceSource20261211(source, 85, 7)
	require.NoError(t, err)
	price.Version = 2
	require.NoError(t, db.Create(&price).Error)
	activate := func(id int64, protocol string) {
		t.Helper()
		snapshot := model.ZTAPIModelPublicationSnapshot{ID: id, ModelConfigID: 85, ModelVersion: uint64(id), SourceModel: source, PublicName: alias,
			Protocol: model.ZTAPIProtocolOpenAICompatible, ProviderFamily: model.ZTAPIProviderOpenAI, EnabledGroups: `["default"]`, AllowedChannelIDs: `[2]`,
			PriceSourceID: price.ID, ImageProtocolContractJSON: protocol, InputPricePerMillion: 3.9, OutputPricePerMillion: 23.4,
			CacheReadRatio: 1, CacheCreationRatio: 1, CacheCreation5mRatio: 1, CacheCreation1hRatio: 1, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1}
		require.NoError(t, db.Create(&snapshot).Error)
		require.NoError(t, db.Model(&model.ZTAPIModelConfig{ID: 85}).Updates(map[string]any{"publication_snapshot_id": id, "version": id}).Error)
		model.InvalidateZTAPIAliasCache()
	}
	_, single, err := types.BuildZTAPIYunxinImageFullTierProtocol20261211(source)
	require.NoError(t, err)
	_, multi, err := types.BuildZTAPIYunxinImageMultiRefProtocol20261211(source)
	require.NoError(t, err)
	var pngData, jpegData, wideJPEG bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 3, 4))
	require.NoError(t, png.Encode(&pngData, img))
	require.NoError(t, jpeg.Encode(&jpegData, img, nil))
	require.NoError(t, jpeg.Encode(&wideJPEG, image.NewRGBA(image.Rect(0, 0, 4097, 1)), nil))
	webpData, err := base64.StdEncoding.DecodeString("UklGRrIBAABXRUJQVlA4TKUBAAAvSsAYAA8w//M///MfeJAkbXvaSG7m8Q3GfYSBJekwQztm/IcZlgwnmWImn2BK7aFmBtnVir6q//8VOkFE/xm4baTIu8c48ArEo6+B3zFKYln3pqClSCKX0begFTAXFOLXHSyF8cCNcZEG4OywuA4KVVfJCiArU7GAgJI8+lJP/OKMT/fBAjevg1cYB7YVkFuWga2lyPi5I0HFy5YTpWIHg0RZpkniRVW9odHAKOwosWuOGdxIyn2OvaCDvhg/we6TwadPBPbqBV58MsLmMJ8yZnOWk8SRz4N+QoyPL+MnamzMvcE1rHNEr91F9GKZPVUcS9w7PhhH36suB9qPeYb/oLk6cuTiJ0wOK3m5h1cKjW6EVZCYMK7dxcKCBdgP9HkKr9gkAO2P8GKZGWVdIAatQa+1IDpt6qyorVwdy01xdW8Jkfk6xjEXmVQQ+HQdFr6OKhIN34dXWq0+0qr6EJSCeeVLH9+gvGTLyqM65PQ44ihzlTXxQKjKbAvshXgir7Lil9w4L2bvMycmjQcqXaMCO6BlY28i+FOLzbfI1vEqxAhotocAAA==")
	require.NoError(t, err)
	refs := []offlineImageReference{{"image[]", "image/png", pngData.Bytes(), 0}, {"image[]", "image/jpeg", jpegData.Bytes(), 0}, {"image[]", "image/webp", webpData, 0}}
	client := service.GetHttpClient()
	oldTransport := client.Transport
	t.Cleanup(func() { client.Transport = oldTransport })
	hits := 0
	var want []offlineImageReference
	var imageTokens int
	client.Transport = ztapiImageOfflineTransport(func(r *http.Request) (*http.Response, error) {
		hits++
		require.Equal(t, base+"/v1/images/edits", r.URL.String())
		require.Positive(t, r.ContentLength)
		var pending model.ZTAPIRequestSettlement
		require.NoError(t, db.Order("id DESC").First(&pending).Error)
		require.Equal(t, reserved, pending.InitialReservedQuota)
		counted := &offlineImageCountingReader{Reader: r.Body}
		r.Body = io.NopCloser(counted)
		reader, err := r.MultipartReader()
		require.NoError(t, err)
		fields := map[string]string{}
		n := 0
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			if part.FileName() == "" {
				value, err := io.ReadAll(io.LimitReader(part, 1024))
				require.NoError(t, err)
				fields[part.FormName()] = string(value)
				continue
			}
			require.Less(t, n, len(want))
			ref := want[n]
			require.Equal(t, "image", part.FormName())
			require.Equal(t, ref.mime, part.Header.Get("Content-Type"))
			prefix := make([]byte, len(ref.data))
			_, err = io.ReadFull(part, prefix)
			require.NoError(t, err)
			require.Equal(t, ref.data, prefix)
			remaining, err := io.Copy(io.Discard, part)
			require.NoError(t, err)
			require.Equal(t, max(int64(len(prefix)), ref.size), int64(len(prefix))+remaining)
			n++
		}
		require.Equal(t, len(want), n)
		require.Equal(t, map[string]string{"model": source + "-hc", "prompt": "a neutral fixture", "n": "1", "size": "1024x1024", "quality": "low"}, fields)
		_, err = io.Copy(io.Discard, counted)
		require.NoError(t, err)
		require.Equal(t, r.ContentLength, counted.bytes)
		body := fmt.Sprintf(`{"data":[{"b64_json":%q}],"usage":{"input_tokens":%d,"input_tokens_details":{"text_tokens":69,"image_tokens":%d},"output_tokens":258,"output_tokens_details":{"image_tokens":258,"text_tokens":0},"total_tokens":%d}}`,
			base64.StdEncoding.EncodeToString(pngData.Bytes()), 69+imageTokens, imageTokens, 327+imageTokens)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {fmt.Sprintf("req_multiref_fixture_%d", hits)}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	post := func(t *testing.T, n string, files []offlineImageReference) *httptest.ResponseRecorder {
		t.Helper()
		req := offlineImageEditRequest(t, alias, key, n, files)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	checkReject := func(t *testing.T, status int, n string, files []offlineImageReference) {
		t.Helper()
		var settlements, after int64
		beforeHits := hits
		require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Count(&settlements).Error)
		rec := post(t, n, files)
		require.Equal(t, status, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"type":"invalid_request_error"`)
		require.Equal(t, beforeHits, hits)
		require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Count(&after).Error)
		require.Equal(t, settlements, after)
		assertClean(t)
	}
	activate(3085, single)
	checkReject(t, 400, "1", refs)
	tooLargeLegacy := refs[0]
	tooLargeLegacy.size = 33 << 20
	checkReject(t, 413, "1", []offlineImageReference{tooLargeLegacy})
	activate(4085, multi)
	mixed := append([]offlineImageReference(nil), refs...)
	mixed[0].field = "image"
	for _, invalid := range []struct {
		name, n string
		files   []offlineImageReference
	}{
		{"n=2", "2", refs}, {"mixed names", "1", mixed}, {"missing files", "1", nil},
		{"11 files", "1", slices.Repeat(refs[:1], 11)},
		{"mask", "1", []offlineImageReference{{"mask", "image/png", pngData.Bytes(), 0}}},
		{"unsupported", "1", []offlineImageReference{{"image", "", []byte("GIF89a"), 0}}},
		{"bad WebP configuration", "1", []offlineImageReference{{"image", "", webpData[:16], 0}}},
		{"dimensions", "1", []offlineImageReference{{"image", "", wideJPEG.Bytes(), 0}}},
		{"file limit", "1", []offlineImageReference{{"image", "image/png", pngData.Bytes(), (20 << 20) + 1}}},
	} {
		t.Run(invalid.name, func(t *testing.T) { checkReject(t, 400, invalid.n, invalid.files) })
	}
	large := make([]offlineImageReference, 10)
	for i := range large {
		large[i] = refs[i%len(refs)]
		large[i].field = "image"
		large[i].size = 9 << 20
	}
	large[0].size, large[9].size = 20<<20, 8<<20
	tooLarge := append([]offlineImageReference(nil), large...)
	tooLarge[9].size++
	checkReject(t, 400, "1", tooLarge)
	var totalCharge int64
	for _, tc := range []struct {
		files []offlineImageReference
		toks  int
		quota int64
	}{{refs, 768, 5549}, {large, 65536, 207625}} {
		want, imageTokens = tc.files, tc.toks
		rec := post(t, "1", tc.files)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var done model.ZTAPIRequestSettlement
		require.NoError(t, db.Order("id DESC").First(&done).Error)
		require.Equal(t, model.ZTAPISettlementSettled, done.Status)
		require.Equal(t, tc.quota, done.ChargedQuota)
		var settlement model.BalanceLedger
		require.NoError(t, db.Where("request_id = ? AND source_type = ?", done.RequestID, model.BalanceLedgerSourceUsageSettlement).First(&settlement).Error)
		require.Equal(t, reserved-tc.quota, settlement.Delta)
		totalCharge += tc.quota
		assertClean(t)
	}
	var billedUser model.User
	require.NoError(t, db.First(&billedUser, user.Id).Error)
	require.EqualValues(t, int64(user.Quota)-totalCharge, billedUser.Quota)
	require.Equal(t, 2, hits)
}

type offlineImageCountingReader struct {
	io.Reader
	bytes int64
}

func (r *offlineImageCountingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.bytes += int64(n)
	return n, err
}
