package controller

import (
	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/agentydragon/ducktape/cluster/providers/homeassistant/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/providerconfig"
)

func Setup(mgr ctrl.Manager, o controller.Options) error {
	return providerconfig.Setup(mgr, o, &v1alpha1.ProviderConfigUsage{}, &v1alpha1.ProviderConfig{}, &v1alpha1.ClusterProviderConfig{})
}
