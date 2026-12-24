package health

// Problem codes set in ComponentStatus.Code. They are part of the API
// contract: repairs and clients match on them, so never rename one. Summaries
// and recommendations are free text and may change at any time.
const (
	CodeWindowsVersionUnreadable = "WINDOWS_VERSION_UNREADABLE"

	CodeVirtualizationDisabled = "VIRTUALIZATION_DISABLED"
	CodeSLATUnavailable        = "SLAT_UNAVAILABLE"
	CodeVMPlatformMissing      = "VM_PLATFORM_MISSING"
	CodeVMComputeStopped       = "VMCOMPUTE_STOPPED"
	CodeWSLServiceStopped      = "WSL_SERVICE_STOPPED"
	CodeVirtualizationUnknown  = "VIRTUALIZATION_UNAVAILABLE"

	CodeWSLNotInstalled = "WSL_NOT_INSTALLED"
	CodeWSLQueryFailed  = "WSL_QUERY_FAILED"
	CodeWSLNoDistro     = "WSL_NO_DISTRO"
	CodeWSLBootFailed   = "WSL_BOOT_FAILED"

	CodeKernelOutdated = "KERNEL_OUTDATED"

	CodeWSLDNSFailed   = "WSL_DNS_FAILED"
	CodeNetworkOffline = "NETWORK_OFFLINE"

	CodeDockerUnreachable = "DOCKER_UNREACHABLE"
	CodeDockerCLIMissing  = "DOCKER_CLI_MISSING"
	CodeDockerDaemonDown  = "DOCKER_DAEMON_DOWN"
)
