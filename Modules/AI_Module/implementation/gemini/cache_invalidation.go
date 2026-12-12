package gemini

// InvalidateConfiguration retires every cached provider client associated
// with the configuration. Active executions keep their leases until release.
func (a *Adapter) InvalidateConfiguration(configurationRef string) error {
	if a == nil || a.clientCache == nil {
		return nil
	}
	return a.clientCache.InvalidateConfiguration(configurationRef)
}
