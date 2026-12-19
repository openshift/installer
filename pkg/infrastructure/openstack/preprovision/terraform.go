package preprovision

// SetTerraformEnvironment is retained for compatibility with bootstrap destruction.
// TODO(CORS-4121): Remove this no-op and its caller when cleaning up Terraform hooks.
func SetTerraformEnvironment() error {
	return nil
}
