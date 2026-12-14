package tests

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/rcook/enmaas-cli/internal/apikeys"
	"github.com/rcook/enmaas-cli/internal/metering"
	"github.com/rcook/enmaas-cli/internal/modelregistry"
	"github.com/rcook/enmaas-cli/internal/praxis"
)

func TestContractShapes(t *testing.T) {
	contracts := []struct {
		name         string
		fixture      string
		responseType reflect.Type
		value        any
	}{
		{name: "partner user key", fixture: "contracts/partner-user-key.json", responseType: reflect.TypeOf(metering.PartnerUserKey{}), value: metering.PartnerUserKey{}},
		{name: "api key create", fixture: "contracts/api-key-create.json", responseType: reflect.TypeOf(apikeys.CreateResponse{}), value: apikeys.CreateResponse{}},
		{name: "model catalog", fixture: "contracts/model-catalog.json", responseType: reflect.TypeOf(metering.ModelCatalogResponse{}), value: metering.ModelCatalogResponse{}},
		{name: "public model catalog", fixture: "contracts/public-model-catalog.json", responseType: reflect.TypeOf(metering.PublicModelCatalog{}), value: metering.PublicModelCatalog{}},
		{name: "registry catalog", fixture: "contracts/registry-catalog.json", responseType: reflect.TypeOf(modelregistry.Catalog{}), value: modelregistry.Catalog{}},
		{name: "registry registration", fixture: "contracts/registry-registration.json", responseType: reflect.TypeOf(modelregistry.Registration{}), value: modelregistry.Registration{}},
		{name: "registry removal", fixture: "contracts/registry-removal.json", responseType: reflect.TypeOf(modelregistry.Removal{}), value: modelregistry.Removal{}},
		{name: "registry definition", fixture: "contracts/registry-definition.json", responseType: reflect.TypeOf(modelregistry.Definition{}), value: modelregistry.Definition{}},
		{name: "gateway model catalog", fixture: "contracts/gateway-model-catalog.json", responseType: reflect.TypeOf(praxis.ModelCatalog{}), value: praxis.ModelCatalog{}},
		{name: "usage report", fixture: "contracts/usage-report.json", responseType: reflect.TypeOf(metering.PartnerUsersUsageReport{}), value: metering.PartnerUsersUsageReport{}},
		{name: "policy decision", fixture: "contracts/policy-decision.json", responseType: reflect.TypeOf(metering.PolicyDecision{}), value: metering.PolicyDecision{}},
		{name: "user quota", fixture: "contracts/user-quota.json", responseType: reflect.TypeOf(metering.UserQuota{}), value: metering.UserQuota{}},
	}

	for _, contract := range contracts {
		t.Run(contract.name, func(t *testing.T) {
			encoded, err := json.Marshal(contract.value)
			if err != nil {
				t.Fatalf("marshal response: %v", err)
			}
			var actual map[string]any
			if err := json.Unmarshal(encoded, &actual); err != nil {
				t.Fatalf("decode actual response: %v", err)
			}

			fixtureBytes, err := os.ReadFile(contract.fixture)
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			var fixture map[string]any
			if err := json.Unmarshal(fixtureBytes, &fixture); err != nil {
				t.Fatalf("decode fixture: %v", err)
			}

			jsonFields := topLevelJSONFields(contract.responseType)
			for _, key := range topLevelKeys(actual) {
				if _, ok := fixture[key]; !ok {
					t.Errorf("response type emits unexpected contract key %q", key)
				}
			}
			for _, key := range topLevelKeys(fixture) {
				options, represented := jsonFields[key]
				if !represented {
					t.Errorf("fixture key %q is not represented by the response type", key)
					continue
				}
				_, required := actual[key]
				if !required && !strings.Contains(options, "omitempty") {
					t.Errorf("required fixture key %q is omitted by a zero-value response", key)
				}
			}
		})
	}
}

func topLevelKeys(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func topLevelJSONFields(responseType reflect.Type) map[string]string {
	fields := make(map[string]string)
	for index := 0; index < responseType.NumField(); index++ {
		name, options, _ := strings.Cut(responseType.Field(index).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fields[name] = options
	}
	return fields
}
