package main

import (
	"fmt"

	"pride-ai-module/configuration"
	"pride-ai-module/credential"
)

// newConfigurationManagementService binds the same HostKeyProvider used by
// Envelope v1 storage to the Host provisioning flow. A nil Host provisioner
// is possible only when the caller explicitly selected legacy compatibility
// mode; Host-backed mode fails closed if its provisioning payload writer is
// unavailable.
func newConfigurationManagementService(
	store configuration.ConfigurationStore,
	resolver *credential.Service,
	host credential.CredentialProvisioner,
	payloadWriter credential.ProvisioningPayloadWriter,
) (*configuration.ConfigurationService, *credential.CredentialProvisioningService, error) {
	return newConfigurationManagementServiceWithJournal(store,resolver,host,payloadWriter,nil)
}

// newConfigurationManagementServiceWithJournal is the production Host-backed
// composition. The durable journal shares the AI Module database but stores
// only lifecycle metadata, never credential material or provisioning handles.
func newConfigurationManagementServiceWithJournal(
	store configuration.ConfigurationStore,
	resolver *credential.Service,
	host credential.CredentialProvisioner,
	payloadWriter credential.ProvisioningPayloadWriter,
	journal credential.ProvisioningJournal,
) (*configuration.ConfigurationService, *credential.CredentialProvisioningService, error) {
	if host == nil {
		if resolver == nil { return nil,nil,fmt.Errorf("legacy credential resolver must not be nil") }
		return configuration.NewConfigurationService(store,resolver),nil,nil
	}
	if payloadWriter==nil{return nil,nil,fmt.Errorf("Host credential provisioning payload writer must not be nil")}
	provisioner,err:=credential.NewCredentialProvisioningServiceWithJournal(
		host,payloadWriter,journal,credential.DefaultCredentialProvisioningTTL,
	)
	if err!=nil{return nil,nil,fmt.Errorf("create Host credential provisioning service: %w",err)}
	return configuration.NewConfigurationServiceWithProvisioner(store,resolver,provisioner),provisioner,nil
}

func bootstrapCredentialCleanupFor(
	provisioner *credential.CredentialProvisioningService,
	legacy *credential.Service,
) bootstrapCredentialCleanup {
	if provisioner != nil {
		return provisioner.RevokeCredential
	}
	if legacy != nil {
		return legacy.Delete
	}
	return nil
}
