package sandbox

// Start starts a stopped sandbox. It runs a trivial command through the
// backend's exec path, which boots the sandbox without launching an agent.
func Start(sandboxName string) error {
	cmd := Command("exec", sandboxName, "true")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return CommandError("failed to start sandbox "+sandboxName, err, output)
	}
	return nil
}

// StartIfExists starts a sandbox if it exists and is stopped.
func StartIfExists(sandboxName string) error {
	exists, err := Exists(sandboxName)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	running, err := IsRunning(sandboxName)
	if err != nil {
		return err
	}
	if running {
		return nil
	}
	return Start(sandboxName)
}

// Restart stops a sandbox if it is running and then starts it again. It is
// used by `cloma restart` and the menu bar app's quick actions.
func Restart(sandboxName string) error {
	if err := StopIfExists(sandboxName); err != nil {
		return err
	}
	return Start(sandboxName)
}
