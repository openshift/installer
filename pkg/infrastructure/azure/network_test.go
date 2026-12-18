package azure

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork/v2"
	"github.com/stretchr/testify/assert"
)

const (
	testNatRuleID   = "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Network/loadBalancers/lb/inboundNatRules/infra_ssh_in"
	testNatRuleIDv6 = "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Network/loadBalancers/lb/inboundNatRules/infra_ssh_in_v6"
)

func testIPConfig(version *armnetwork.IPVersion, natRuleIDs ...string) *armnetwork.InterfaceIPConfiguration {
	rules := make([]*armnetwork.InboundNatRule, 0, len(natRuleIDs))
	for _, id := range natRuleIDs {
		rules = append(rules, &armnetwork.InboundNatRule{ID: to.Ptr(id)})
	}
	return &armnetwork.InterfaceIPConfiguration{
		Properties: &armnetwork.InterfaceIPConfigurationPropertiesFormat{
			PrivateIPAddressVersion:     version,
			LoadBalancerInboundNatRules: rules,
		},
	}
}

func natRuleIDs(ipConfig *armnetwork.InterfaceIPConfiguration) []string {
	ids := []string{}
	for _, rule := range ipConfig.Properties.LoadBalancerInboundNatRules {
		ids = append(ids, *rule.ID)
	}
	return ids
}

func TestAttachInboundNatRule(t *testing.T) {
	ipv4 := to.Ptr(armnetwork.IPVersionIPv4)
	ipv6 := to.Ptr(armnetwork.IPVersionIPv6)

	cases := []struct {
		name        string
		ipConfigs   []*armnetwork.InterfaceIPConfiguration
		ruleID      string
		isIPv6Rule  bool
		wantChanged bool
		wantRuleIDs [][]string
	}{
		{
			name:        "attaches IPv4 rule to config without an explicit IP version",
			ipConfigs:   []*armnetwork.InterfaceIPConfiguration{testIPConfig(nil)},
			ruleID:      testNatRuleID,
			wantChanged: true,
			wantRuleIDs: [][]string{{testNatRuleID}},
		},
		{
			name:        "attaches IPv6 rule to the IPv6 config only",
			ipConfigs:   []*armnetwork.InterfaceIPConfiguration{testIPConfig(ipv4, testNatRuleID), testIPConfig(ipv6)},
			ruleID:      testNatRuleIDv6,
			isIPv6Rule:  true,
			wantChanged: true,
			wantRuleIDs: [][]string{{testNatRuleID}, {testNatRuleIDv6}},
		},
		{
			name:        "attaches only to the first matching config",
			ipConfigs:   []*armnetwork.InterfaceIPConfiguration{testIPConfig(ipv4), testIPConfig(ipv4)},
			ruleID:      testNatRuleID,
			wantChanged: true,
			wantRuleIDs: [][]string{{testNatRuleID}, {}},
		},
		{
			name:        "skips a rule that is already attached",
			ipConfigs:   []*armnetwork.InterfaceIPConfiguration{testIPConfig(ipv4, testNatRuleID), testIPConfig(ipv6)},
			ruleID:      testNatRuleID,
			wantChanged: false,
			wantRuleIDs: [][]string{{testNatRuleID}, {}},
		},
		{
			name:        "matches existing rule IDs case-insensitively",
			ipConfigs:   []*armnetwork.InterfaceIPConfiguration{testIPConfig(ipv4, testNatRuleID)},
			ruleID:      "/SUBSCRIPTIONS/sub/resourcegroups/RG/providers/Microsoft.Network/loadBalancers/lb/inboundNatRules/infra_ssh_in",
			wantChanged: false,
			wantRuleIDs: [][]string{{testNatRuleID}},
		},
		{
			name:        "reports no change when no config matches the IP version",
			ipConfigs:   []*armnetwork.InterfaceIPConfiguration{testIPConfig(ipv4)},
			ruleID:      testNatRuleIDv6,
			isIPv6Rule:  true,
			wantChanged: false,
			wantRuleIDs: [][]string{{}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed := attachInboundNatRule(tc.ipConfigs, &armnetwork.InboundNatRule{ID: to.Ptr(tc.ruleID)}, tc.isIPv6Rule)
			assert.Equal(t, tc.wantChanged, changed)
			for i, ipConfig := range tc.ipConfigs {
				assert.Equal(t, tc.wantRuleIDs[i], natRuleIDs(ipConfig), "ip config %d", i)
			}
		})
	}
}
