package main

import (
	"testing"

	"github.com/QuantumNous/new-api/support"
)

func TestGrayConfigCannotReusePrimaryOrActivateGlobally(t *testing.T) {
	base := runtimeConfig{Provider: support.ProviderConfig{APIKey: t.Name()}, Bridge: &bridgeConfig{}}
	if err := base.validateGray(); err != nil {
		t.Fatal("legacy configuration must work")
	}
	g := &grayConfig{ChatID: -321, Provider: support.ProviderConfig{ChannelID: 4, Endpoint: "https://www.xcloudtoken.com/v1/messages", Model: "claude-haiku-5-5", Group: "claude-max", Supplier: "xcloud", APIKey: t.Name() + "-dedicated", VisionEnabled: true}}
	base.Gray = g
	if err := base.validateGray(); err != nil {
		t.Fatal("valid canary identity rejected")
	}
	for _, mutate := range []func(*runtimeConfig){
		func(c *runtimeConfig) { c.Gray.ChatID = 0 },
		func(c *runtimeConfig) { c.Gray.ChatID = 321 },
		func(c *runtimeConfig) { c.Bridge = nil },
		func(c *runtimeConfig) { c.Gray.Provider.APIKey = c.Provider.APIKey },
		func(c *runtimeConfig) { c.Gray.Provider.APIKey = "" },
		func(c *runtimeConfig) { c.Gray.Provider.Model = "other" },
		func(c *runtimeConfig) { c.Gray.Provider.Group = "other" },
		func(c *runtimeConfig) { c.Gray.Provider.ChannelID = 8 },
		func(c *runtimeConfig) { c.Gray.Provider.Endpoint = "https://www.xcloudtoken.com/v1/chat/completions" },
		func(c *runtimeConfig) { c.Gray.Provider.Supplier = "other" },
		func(c *runtimeConfig) { c.Gray.Provider.VisionEnabled = false },
	} {
		c := base
		v := *g
		c.Gray = &v
		mutate(&c)
		if c.validateGray() == nil {
			t.Fatal("unsafe gray identity accepted")
		}
	}
}
