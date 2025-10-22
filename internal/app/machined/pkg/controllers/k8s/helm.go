// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.
package k8s

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/hashicorp/go-multierror"
	"github.com/siderolabs/gen/optional"
	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	k8sadapter "github.com/siderolabs/talos/internal/app/machined/pkg/adapters/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/getter"
	"helm.sh/helm/v3/pkg/repo"
)

// INFO: ici des exemple pour templatiser du helm via go sans tirer la terre entière:
// https://github.com/slok/go-helm-template/blob/main/helm/helm.go

// HelmController render helm installation manifests
type HelmController struct{}

func (ctrl *HelmController) Name() string {
	return "k8s.HelmController"
}

// package main
//
// import (
// 	"context"
// 	"fmt"
// 	"log"
//
// 	"helm.sh/helm/v3/pkg/action"
// 	"helm.sh/helm/v3/pkg/chart/loader"
// 	"helm.sh/helm/v3/pkg/cli"
// 	"helm.sh/helm/v3/pkg/downloader"
// 	"helm.sh/helm/v3/pkg/getter"
// )
//
// func main() {
// 	// Initialize Helm settings
// 	settings := cli.New()
//
// 	// Create a new action configuration
// 	actionConfig := new(action.Configuration)
// 	if err := actionConfig.Init(settings.RESTClientGetter(), settings.Namespace(), "secret", log.Printf); err != nil {
// 		log.Fatalf("Failed to initialize action config: %v", err)
// 	}
//
// 	// Create an install client
// 	installClient := action.NewInstall(actionConfig)
// 	installClient.DryRun = true // Set DryRun to true to generate manifests without installing
// 	installClient.ReleaseName = "my-release"
// 	installClient.Namespace = settings.Namespace()
// 	installClient.CreateNamespace = true // Create the namespace if it doesn't exist
//
// 	// Specify the chart to install. This could be a local path, a repository URL, etc.
// 	// For this example, let's assume a local chart named "mychart" in the current directory.
// 	chartPath, err := installClient.ChartPathOptions.LocateChart("./mychart", settings)
// 	if err != nil {
// 		log.Fatalf("Failed to locate chart: %v", err)
// 	}
//
// 	// Load the chart
// 	chart, err := loader.Load(chartPath)
// 	if err != nil {
// 		log.Fatalf("Failed to load chart: %v", err)
// 	}
//
// 	// You can set values for the chart here.
// 	// For example:
// 	// installClient.Values = map[string]interface{}{
// 	// 	"image": "nginx:latest",
// 	// 	"replicaCount": 2,
// 	// }
//
// 	// Run the install action in dry-run mode to get the manifests
// 	release, err := installClient.Run(chart, nil) // nil for values, as we set them on installClient
// 	if err != nil {
// 		log.Fatalf("Failed to run install (dry-run): %v", err)
// 	}
//
// 	// The generated manifests are in release.Manifest
// 	fmt.Println("Generated Manifests:")
// 	fmt.Println(release.Manifest)
// }
//

func (ctrl *HelmController) Inputs() []controller.Input {
	return []controller.Input{
		{
			Namespace: k8s.ControlPlaneNamespaceName,
			Type:      k8s.HelmConfigType,
			Kind:      controller.InputWeak,
		},
		{
			Namespace: network.NamespaceName,
			Type:      network.StatusType,
			ID:        optional.Some(network.StatusID),
			Kind:      controller.InputWeak,
		},
	}
}

func (ctrl *HelmController) Outputs() []controller.Output {
	return []controller.Output{
		{
			Type: k8s.ManifestType,
			Kind: controller.OutputExclusive,
		},
	}
}

func (ctrl *HelmController) Run(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.EventCh():
		}

		// wait for network to be ready as networking is required to download extra manifests
		networkResource, err := safe.ReaderGetByID[*network.Status](ctx, r, network.StatusID)
		if err != nil {
			if state.IsNotFoundError(err) {
				continue
			}

			return err
		}

		networkStatus := networkResource.TypedSpec()

		if !(networkStatus.AddressReady && networkStatus.ConnectivityReady) {
			continue
		}

		helmDeployments, err := safe.ReaderListAll[*k8s.HelmConfig](ctx, r)
		if err != nil {
			if state.IsNotFoundError(err) {
				if err = ctrl.teardownAll(ctx, r); err != nil {
					return fmt.Errorf("error tearing down: %w", err)
				}
				// continue
			}

			return err
		}

		var multiErr *multierror.Error

		present := map[resource.ID]struct{}{}

		for helmDeployment := range helmDeployments.All() {
			if err := ctrl.process(ctx, r, logger, helmDeployment.TypedSpec()); err != nil {
				multiErr = multierror.Append(multiErr, err)
			}
			present[helmDeployment.TypedSpec().Name] = struct{}{}
		}

		if multiErr.ErrorOrNil() != nil {
			return multiErr.ErrorOrNil()
		}

		allManifests, err := r.List(ctx, resource.NewMetadata(k8s.ControlPlaneNamespaceName, k8s.ManifestType, "", resource.VersionUndefined))
		if err != nil {
			return fmt.Errorf("error listing extra manifests: %w", err)
		}

		for _, manifest := range allManifests.Items {
			if manifest.Metadata().Owner() != ctrl.Name() {
				continue
			}

			if _, exists := present[manifest.Metadata().ID()]; !exists {
				if err = r.Destroy(ctx, manifest.Metadata()); err != nil {
					return fmt.Errorf("error cleaning up extra manifest: %w", err)
				}
			}
		}

		r.ResetRestartBackoff()
	}
}

func (ctrl *HelmController) process(ctx context.Context, r controller.Runtime, logger *zap.Logger, deployment *k8s.HelmConfigSpec) (err error) {
	tmpDir, err := os.MkdirTemp("", "helm")
	if err != nil {
		return err
	}

	defer os.RemoveAll(tmpDir) //nolint:errcheck

	settings := cli.New()
	settings.RepositoryCache = tmpDir
	settings.RepositoryConfig = tmpDir
	settings.RegistryConfig = tmpDir
	settings.PluginsDirectory = tmpDir

	actionConfig := new(action.Configuration)
	if err := actionConfig.Init(settings.RESTClientGetter(), deployment.Namespace, "secret", log.Printf); err != nil {
		return fmt.Errorf("failed to initialize action config: %v", err)
	}

	// Templating action
	installClient := action.NewInstall(actionConfig)
	installClient.CreateNamespace = true // Create the namespace if it doesn't exist
	installClient.DryRun = true          // Set DryRun to true to generate manifests without installing
	installClient.IncludeCRDs = true
	installClient.ReleaseName = deployment.Name
	installClient.Namespace = deployment.Namespace

	chartRepo, err := repo.NewChartRepository(&repo.Entry{
		Name: deployment.Name, // A name for the repository
		URL:  deployment.Url,
	}, getter.All(settings))
	if err != nil {
		return fmt.Errorf("failed to create chart repository: %v", err)
	}

	if _, err := chartRepo.DownloadIndexFile(); err != nil {
		return fmt.Errorf("Failed to download chart repository index: %v", err)
	}

	// Locate the chart from the repository
	// The chartName here should be the name of the chart within the repository (e.g., "nginx", not "bitnami/nginx")
	chartPath, err := installClient.ChartPathOptions.LocateChart(deployment.Name, settings)
	if err != nil {
		return fmt.Errorf("Failed to locate chart: %v", err)
	}

	chart, err := loader.Load(chartPath)
	if err != nil {
		return fmt.Errorf("Failed to load chart: %v", err)
	}

	// Process values
	values := map[string]interface{}{}
	if err := yaml.Unmarshal([]byte(deployment.Values), &values); err != nil {
		return fmt.Errorf("failed to marshal yaml values: %v", err)
	}

	release, err := installClient.Run(chart, values) // nil for values, as we set them on installClient
	if err != nil {
		return fmt.Errorf("Failed to run install (dry-run): %v", err)
	}

	if err = safe.WriterModify(ctx, r, k8s.NewManifest(k8s.ControlPlaneNamespaceName, deployment.Name),
		func(r *k8s.Manifest) error {
			return k8sadapter.Manifest(r).SetYAML([]byte(release.Manifest))
		}); err != nil {
		return fmt.Errorf("error updating manifests: %w", err)
	}

	return nil
}

func (ctrl *HelmController) teardownAll(ctx context.Context, r controller.Runtime) error {
	deployments, err := r.List(ctx, resource.NewMetadata(k8s.ControlPlaneNamespaceName, k8s.HelmConfigType, "", resource.VersionUndefined))
	if err != nil {
		return fmt.Errorf("error listing manifests: %w", err)
	}

	for _, deployment := range deployments.Items {
		if deployment.Metadata().Owner() != ctrl.Name() {
			continue
		}

		if err = r.Destroy(ctx, deployment.Metadata()); err != nil {
			return fmt.Errorf("error destroying manifest: %w", err)
		}
	}

	return nil
}
