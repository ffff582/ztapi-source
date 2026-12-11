package types

import (
	"errors"
	"maps"
	"reflect"
)

const ZTAPIYunxinImagePolicy20261211 = "yunxin_image_native_20261211"

func ZTAPIYunxinImagePhysicalModel20261211(source string) string {
	switch source {
	case "gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst":
		return source + "-hc"
	default:
		return ""
	}
}

func BuildZTAPIYunxinImageProtocol20261211(source string) (ZTAPIImageProtocolContract, string, error) {
	if ZTAPIYunxinImagePhysicalModel20261211(source) == "" {
		return ZTAPIImageProtocolContract{}, "", errors.New("unverified Yunxin image model")
	}
	return SealZTAPIImageProtocolContract(ztapiYunxinImageProtocol20261211(source))
}

func ztapiYunxinImageProtocol20261211(source string) ZTAPIImageProtocolContract {
	return ZTAPIImageProtocolContract{
		Version: ZTAPIImageProtocolContractVersionV2, EvidenceVersion: ZTAPIImageEvidenceVersion,
		ProviderModel: source, UpstreamModel: ZTAPIYunxinImagePhysicalModel20261211(source),
		EndpointType: ZTAPIImageEndpointGeneration, Method: "POST", Path: "/v1/images/generations",
		WireProtocol: ZTAPIImageWireProtocolOpenAIImages, ProviderPath: "/v1/images/generations",
		Capabilities: ZTAPIImageCapabilities{Sizes: []string{"1024x1024"}, Qualities: []string{"low"},
			ResponseFormats: []string{"b64_json"}, MinCount: 1, MaxCount: 1},
		Response: ZTAPIImageResponseContract{Schema: "object_results_array", ResultsField: "data", ResultFields: map[string]string{"b64_json": "b64_json"}},
		Usage: ZTAPIImageUsageContract{UsageField: "usage", TotalField: "total_tokens", TotalSemantics: "sum_of_dimensions", CacheSemantics: "not_reported",
			Fields: map[string]string{"text_input": "input_tokens_details.text_tokens", "image_input": "input_tokens_details.image_tokens", "image_output": "output_tokens_details.image_tokens"}},
		Reservations: []ZTAPIImageReservationAuthority{{Size: "1024x1024", Quality: "low", ResponseFormat: "b64_json", N: 1,
			MaximumDimensions: map[string]string{"text_input": "32000", "image_input": "0", "image_output": "8192"}}},
		RequestIDSource: ZTAPIResponseIDSourceHeader, RequestIDKey: "x-request-id",
		UpstreamRequestFields: map[string]string{
			"model": ZTAPIImageRequestFieldRequired, "prompt": ZTAPIImageRequestFieldRequired, "n": ZTAPIImageRequestFieldRequired,
			"size": ZTAPIImageRequestFieldRequired, "quality": ZTAPIImageRequestFieldRequired, "response_format": ZTAPIImageRequestFieldOmit,
		},
	}
}

func IsZTAPIYunxinImageUsageProtocol(contract ZTAPIImageProtocolContract) bool {
	return contract.UpstreamModel != "" && contract.UpstreamModel == ZTAPIYunxinImagePhysicalModel20261211(contract.ProviderModel)
}

func IsZTAPIYunxinImageRoute20261211(channel int, baseURL string, source string, physical string) bool {
	return channel == 2 && (baseURL == "https://ai.yunxinapi.com/hub" || baseURL == "https://ai.yunxinapi.com/hub/") &&
		physical != "" && physical == ZTAPIYunxinImagePhysicalModel20261211(source)
}

// The alternate wire name is only permitted with the exact replayed selector and evidence schema.
func validateZTAPIYunxinImageProtocol20261211(contract ZTAPIImageProtocolContract) error {
	if contract.UpstreamModel == "" {
		return nil
	}
	if !IsZTAPIYunxinImageUsageProtocol(contract) {
		return errors.New("unverified Yunxin image wire model")
	}
	expected := ztapiYunxinImageProtocol20261211(contract.ProviderModel)
	contract.EvidenceHash = ""
	if !reflect.DeepEqual(contract, expected) {
		return errors.New("Yunxin image protocol differs from frozen generation-only contract")
	}
	return nil
}

func ZTAPIYunxinImageOfficialTokenPrices20261211() map[string]string {
	return maps.Clone(ztapiYunxinImageOfficialTokenPrices20261211)
}

var ztapiYunxinImageOfficialTokenPrices20261211 = map[string]string{
	"text_input": "5", "text_cached_input": "1.25", "image_input": "8", "image_cached_input": "2", "image_output": "30",
}
