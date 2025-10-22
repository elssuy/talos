// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package k8s

import (
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/resource/protobuf"
	"github.com/cosi-project/runtime/pkg/resource/typed"

	"github.com/siderolabs/talos/pkg/machinery/proto"
)

// INFO: Ici c'est la resoruce helm pour permettre de déployer des chart helm

// HelmConfigType is type of HelmConfig resource
const HelmConfigType = resource.Type("HelmConfig.kubernetes.talos.dev")

// HelmConfig represents configuration for helm manifests.
type HelmConfig = typed.Resource[HelmConfigSpec, HelmConfigExtensions]

// HelmConfigSpec is cconfiguration for helm manifests.
// gotagsrewrite:gen
type HelmConfigSpec struct {
	Name      string `yaml:"name" protobuf:"1"`
	Namespace string `yaml:"namespace" protobuf:"2"`
	Url       string `yaml:"url" protobuf:"3"`
	Version   string `yaml:"version" protobuf:"4"`
	Values    string `yaml:"values" protobuf:"5"`
}

type HelmConfigExtensions struct{}

// NewBootstrapManifestsConfig returns new BootstrapManifestsConfig resource.
func NewHelmConfig(namespace resource.Namespace, id resource.ID) *HelmConfig {
	return typed.NewResource[HelmConfigSpec, HelmConfigExtensions](
		resource.NewMetadata(namespace, HelmConfigType, id, resource.VersionUndefined),
		HelmConfigSpec{})
}

// ResourceDefinition implements meta.ResourceDefinitionProvider interface.
func (HelmConfigExtensions) ResourceDefinition() meta.ResourceDefinitionSpec {
	return meta.ResourceDefinitionSpec{
		Type:             BootstrapManifestsConfigType,
		DefaultNamespace: ControlPlaneNamespaceName,
	}
}

func init() {
	proto.RegisterDefaultTypes()

	err := protobuf.RegisterDynamic[HelmConfigSpec](HelmConfigType, &HelmConfig{})
	if err != nil {
		panic(err)
	}
}
