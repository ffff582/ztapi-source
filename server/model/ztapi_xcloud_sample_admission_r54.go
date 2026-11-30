package model

// Normalized from finance-reviewed-r54.json, after the R54 replay checked each
// receipt against staging and its SHA-256. GPT prompt counts exclude cache hits.
// Each digest identifies one distinct archived bill, including repeated amounts.
const xcloudSampleR54ArchiveSHA = "f03218dd10f76573a75b7497a9141749e61aa6e0bd28a95f5e9ea94b61a82797"

type xcloudSampleR54Bill struct {
	receipt                                          string
	input, output, read, shortWrite, longWrite, cash int64
}

var xcloudSampleR54Bills = map[string][]xcloudSampleR54Bill{
	"claude-haiku-5-5": {
		{"6491fdc6531f4b58524ff5fd84571096d06a802c63fa1c4f38f2750c57bf4d67", 16, 4, 0, 0, 0, 2},
		{"283a053215f0f1ad95a71e37cf52af4e830759162933c003a763bad8f3b6c4e3", 16, 4, 0, 0, 0, 2},
		{"7cb4187e00926b83946af74eda0771459431e0c1b19a409e8f5abf1efeb3fa8a", 6324, 4, 0, 0, 0, 317},
		{"8ba9a08e3ff107fc76f71972823bfef6258b9ebd5507cbdc2d5f26079744890a", 13, 4, 0, 32, 6279, 632},
	},
	"claude-sonnet-5-5": {
		{"6931eef96bc8bfdb9d4441b46e7684e79b21683af4114f0ca97b3811542ed541", 16, 4, 0, 0, 0, 20},
		{"7df7464f1682ddbb5f110878d1c3fe1ee628db6f4bf02c736fd8d5f8f7dd5f51", 16, 4, 0, 0, 0, 20},
		{"52ce8fff5a7ed9f6309be868433fcc9b213ff3873a2044c6174a0c350bd10782", 6399, 4, 0, 0, 0, 6403},
		{"739d956f065e9558b80c79d3b1761fd9d336e70bfd2b313b133287c38e42b1e0", 13, 4, 0, 72, 6314, 12735},
		{"ecd3fd6d2c649388e2d8afdc007446c611e8f29798c7bab9156aa8d38f61dc69", 17, 4, 0, 72, 6314, 12739},
	},
	"claude-fable-5-2": {
		{"c4c618bbb1da07780fb2fc80740f414ffbe5390038fc46abe09de55972e868c0", 16, 26, 0, 0, 0, 584},
		{"9088b3c29e2b31cdb23fb488abd0826c121ec70763ede1f97db0b55d7ae6fa99", 16, 46, 0, 0, 0, 984},
		{"10d45303aae6cf1265587ca3346bbbae39828535c3f26e96a8dd64ef28ae95ff", 6397, 21, 0, 0, 0, 26008},
		{"4f88f6a08a38b3b63e01b5d61c072ba9fb5665d1072df6b0c93ab5689a416a10", 13, 13, 0, 291, 6093, 50511},
		{"6959ef140cc82dbccb14c7d7bc7692c48dd95762f4c4cbfe205e779e13a844d3", 17, 18, 0, 291, 6093, 50627},
	},
	"gpt-6.1-terra": {
		{"c8d458e211ebb3acca0eb98fa5a6cc385a83e63d523dc26c5100329063084d23", 167, 5, 4224, 0, 0, 202},
		{"4f5b74715706a6b6c57855c019749786e16114c52103ea3e2f77c5c27238c978", 167, 5, 4224, 0, 0, 202},
		{"acecb986a437f9f953e3e60b0bc31935f53621aa7cbcff7d6f93392d2688f066", 2155, 5, 4224, 0, 0, 1196},
	},
	"gpt-6.2-astra": {
		{"e36071e8731288be4a77ec1218576ff4cebae239c6f1329f0415230469e2ebfd", 5425, 5, 0, 0, 0, 21800},
		{"4738215777a34620c64285cc8d12bbdc4ec03def5d4d83054eb603c846a1052e", 177, 5, 5248, 0, 0, 1858},
		{"5a95328903fd905dd018f6b3fe646b1e2a31453d1a20d71d601635b67d682f61", 7371, 5, 0, 0, 0, 29584},
	},
	"gpt-6.2-sol": {
		{"4f1d07bd7d3b603d92624dc576c4d4457729e56675d53877ba4f9d223dbd05d8", 935, 5, 3456, 0, 0, 1133},
		{"4aeadf9736ed53724f99fd9b6e77bcb97b5c009b147bca83fb511585c064f648", 935, 5, 3456, 0, 0, 1133},
		{"5093334de5682ab25259a2d636e4bf1f4724fa46875b0cb8025afaf036d0ad98", 2128, 5, 4224, 0, 0, 2364},
	},
}
