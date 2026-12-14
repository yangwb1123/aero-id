package config

import "errors"

// NodeRole selects the work an aero-id process performs.
type NodeRole string

const (
	NodeRoleCombined NodeRole = "combined"
	NodeRoleAPI      NodeRole = "api"
	NodeRoleWorker   NodeRole = "worker"
)

// ResolveNodeRole validates the process role and its prerequisites without
// changing the config or accessing any dependencies. A blank role is combined.
func (c *Config) ResolveNodeRole() (NodeRole, error) {
	role := c.App.NodeRole
	switch role {
	case "", NodeRoleCombined:
		return NodeRoleCombined, nil
	case NodeRoleAPI, NodeRoleWorker:
	default:
		return "", errors.New("app.node_role must be combined, api, or worker")
	}
	if c.Storage.Type != "s3" {
		return "", errors.New("app.node_role api and worker require shared storage.type=s3")
	}
	if c.Database.AutoMigrate {
		return "", errors.New("app.node_role api and worker require database.auto_migrate=false")
	}
	if err := validateStorage(c.Storage); err != nil {
		return "", err
	}
	return role, nil
}
