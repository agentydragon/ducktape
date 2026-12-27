/*
Copyright 2020 The Crossplane Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Adapted from Crossplane provider-template; see ../attic/LICENSE-APACHE-2.0.

// Package providerconfig registers usage accounting for namespaced managed resources.
package providerconfig

import (
	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/event"
	"github.com/crossplane/crossplane-runtime/v2/pkg/ratelimiter"
	pc "github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/providerconfig"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
)

// Setup watches the same namespaced usage records for both config scopes.
// The kind filter routes each record to the config it references.
func Setup(mgr ctrl.Manager, o controller.Options, usage client.Object, configs ...client.Object) error {
	u, err := apiutil.GVKForObject(usage, mgr.GetScheme())
	if err != nil {
		return err
	}
	for _, config := range configs {
		gvk, err := apiutil.GVKForObject(config, mgr.GetScheme())
		if err != nil {
			return err
		}
		name := pc.ControllerName(gvk.GroupKind().String())
		kinds := resource.ProviderConfigKinds{Config: gvk, Usage: u, UsageList: u.GroupVersion().WithKind(u.Kind + "List")}
		r := pc.NewReconciler(mgr, kinds,
			pc.WithLogger(o.Logger.WithValues("controller", name)),
			pc.WithRecorder(event.NewAPIRecorder(mgr.GetEventRecorderFor(name)))) //nolint:staticcheck // crossplane/crossplane#7152
		if err := ctrl.NewControllerManagedBy(mgr).
			Named(name).
			WithOptions(o.ForControllerRuntime()).
			For(config).
			Watches(usage, &resource.EnqueueRequestForProviderConfig{Kind: gvk.Kind}).
			Complete(ratelimiter.NewReconciler(name, r, o.GlobalRateLimiter)); err != nil {
			return err
		}
	}
	return nil
}
