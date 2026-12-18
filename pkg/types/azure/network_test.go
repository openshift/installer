package azure

import "testing"

func TestSplitComputeSubnetEmptyAndNonpositiveInputs(t *testing.T) {
	var nilSubnets *AddressFamilySubnets
	if err := nilSubnets.SplitComputeSubnet(3); err != nil {
		t.Fatalf("SplitComputeSubnet on a nil receiver returned %v", err)
	}

	emptySubnets := &AddressFamilySubnets{}
	if err := emptySubnets.SplitComputeSubnet(3); err != nil {
		t.Fatalf("SplitComputeSubnet on empty subnets returned %v", err)
	}
	if len(emptySubnets.addressFamilySubnets) != 0 || emptySubnets.Length() != 0 {
		t.Fatalf("SplitComputeSubnet changed empty subnet state: %+v", emptySubnets)
	}

	for _, count := range []int{0, -1} {
		subnets := &AddressFamilySubnets{
			addressFamilySubnets: []AddressFamilySubnet{{}},
			length:               1,
		}
		if err := subnets.SplitComputeSubnet(count); err != nil {
			t.Errorf("SplitComputeSubnet(%d) returned %v", count, err)
		}
		if len(subnets.addressFamilySubnets) != 1 || subnets.Length() != 1 {
			t.Errorf("SplitComputeSubnet(%d) changed subnet state: %+v", count, subnets)
		}
	}
}
