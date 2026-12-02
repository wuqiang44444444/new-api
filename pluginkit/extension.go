package pluginkit

// BindExtensionMetadata assigns validated host-extension metadata to an engine.
// Hosts call this before publishing the engine to other goroutines.
func (e *Engine) BindExtensionMetadata(meta Meta) {
	e.key, e.version = meta.Key, meta.Version
}

// ReadMetadataString reads a plugin extension metadata string without coercion.
func ReadMetadataString(object map[string]any, name string) (string, error) {
	return stringMetaField(object, name)
}

// ReadMetadataVersion reads the plugin API version without coercion.
func ReadMetadataVersion(object map[string]any) (int, error) {
	return integerMetaField(object, "apiVersion")
}

// ReadMetadataDescription applies the shared manifest description constraints.
func ReadMetadataDescription(object map[string]any) (LocalizedText, error) {
	return localizedTextMetaField(object, "description", maxMetaDescriptionRunes)
}

// ReadMetadataStringList reads a plugin extension array without coercion.
func ReadMetadataStringList(object map[string]any, name string) ([]string, error) {
	return strictStringSlice(object, name)
}

// ValidPluginVersion checks the version syntax shared across plugin kinds.
func ValidPluginVersion(version string) bool {
	return pluginVersionPattern.MatchString(version)
}
