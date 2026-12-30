package main

import (
	msb "github.com/superradcompany/microsandbox/sdk/go"
)

// vmOptions translates an environment into microsandbox settings.
func vmOptions(name string, e *Environment) []msb.SandboxOption {
	options := []msb.SandboxOption{
		msb.WithImage(e.Image),
		msb.WithCPUs(e.CPUs),
		msb.WithMemory(uint32(e.Memory)),
		msb.WithRootDisk(msb.RootDisk.Managed(uint32(e.Disk))),
		msb.WithIdleTimeout(e.IdleTimeout),
		msb.WithMaxDuration(e.MaxDuration),
		msb.WithLabels(vmLabel),
		msb.WithLabel(environmentLabel, name),
		msb.WithLabel(deleteAfterLabel, e.DeleteAfter.String()),
		msb.WithDetached(), // keeps running when microkeeper restarts
		msb.WithNetwork(networkPolicy(e.Network)),
		// Never lets a VM reach private addresses, whatever the policy says.
		msb.WithDeploymentProfile(msb.DeploymentProfileMultiTenant),
	}
	if len(e.Network.Allow) > 0 {
		// microsandbox blocks HTTPS to an allowed host unless it can check that
		// the encrypted request is really meant for that host.
		options = append(options, msb.WithInterceptTLS())
	}
	for name, secret := range e.Secrets {
		options = append(options, msb.WithSecrets(
			msb.Secret.Env(name, secret.value.reveal(), msb.SecretEnvOptions{Allow: secret.Allow})))
	}
	return options
}

func networkPolicy(n Network) *msb.NetworkConfig {
	if n.Internet {
		return msb.NetworkPolicy.FromProfiles(msb.NetworkProfilePublic)
	}
	if len(n.Allow) == 0 {
		return msb.NetworkPolicy.None()
	}
	policy := &msb.NetworkConfig{
		DefaultEgress:  msb.PolicyActionDeny,
		DefaultIngress: msb.PolicyActionDeny,
	}
	// A rule for a host also allows to resolve its name. There is no general
	// DNS rule, because lookups of other names could carry data out of the VM.
	for _, host := range n.Allow {
		policy.Rules = append(policy.Rules, msb.PolicyRule{
			Action:      msb.PolicyActionAllow,
			Direction:   msb.PolicyDirectionEgress,
			Destination: host,
			Protocol:    msb.PolicyProtocolTCP,
			Port:        "443",
		})
	}
	return policy
}
