// Package wireutil holds what the modules' wiring packages share: the
// route helper and the names under which modules publish their services.
// It imports no module package, so every wiring package can import it.
package wireutil

import (
	"newmill-platform/internal/apihttp"
	"newmill-platform/internal/module"
	"newmill-platform/internal/server"
)

// Names under which the clinic modules publish their services.
const (
	ServiceCustomers = "customers.service" // *custsvc.Service
	ServiceNotes     = "clinical.notes"    // *notes.Service
	ServiceCareTeam  = "clinical.careteam" // *careteam.Service
	// ServiceCareTeamCheck is clinicalapi.ServiceCareTeamCheck, the clinical
	// layer's care-team check, for wiring that reads it by shape and links
	// no clinical package (wire/clinical checks the two agree).
	ServiceCareTeamCheck  = "clinical.oncareteam"
	ServiceClaims         = "claims.service"  // *claimsvc.Service
	ServiceClaimsCoverage = "claims.coverage" // claimsvc.Filing: ClaimsWillBeFiled only

	// Names under which the notifications module publishes its services.
	// ServiceNotifications is the template registry (*notify.Registry):
	// each sending module registers its wording in its own Data hook.
	// ServiceNotifySender is the build's sender (notify.Sender);
	// ServiceNotifySendLog is the send log (notify.SendLog), table 6001.
	ServiceNotifications  = "notifications"
	ServiceNotifySender   = "notifications.sender"
	ServiceNotifySendLog  = "notifications.sendlog"
	ServicePortalPurposes = "portal.purposes" // *portal.Purposes
	ServiceForms          = "forms"           // *formsvc.Service
	ServiceMessaging      = "messaging"       // *messaging.Service

	// Names under which the tasks module publishes its services.
	ServiceTasks      = "tasks"        // *taskssvc.Service
	ServiceTaskOwners = "tasks.owners" // *tasks.Registry: AddOwner in a Data hook

	// ServiceActsFor answers whether one customer (a guardian) may act for
	// another: ActsFor(ctx, tenantID, guardianID, attendeeID) error. The swim
	// module publishes it; the classes module asks.
	ServiceActsFor = "customers.actsfor"
	// ServiceLevelCheck answers whether a customer is at a level:
	// Eligible(ctx, tenantID, attendeeID, levelRef) error. The swim module
	// publishes it; the classes module asks.
	ServiceLevelCheck = "levels.eligible"

	// DocumentOwnerItem is the documents owner type for files on a work item.
	DocumentOwnerItem = "tasks.item"
)

// The core's legacy keys a module's wiring reads through module.Context's
// Env (module.EnvFrom's allow-list, exact names only). The portal listener
// and the video visits' TURN relay run inside the portal module's wiring,
// so their configuration comes from the server's environment.
const (
	EnvPortalAddr   = "NEWMILL_PORTAL_ADDR"    // the portal's listener address
	EnvTurnListen   = "NEWMILL_TURN_LISTEN"    // UDP host:port
	EnvTurnPublicIP = "NEWMILL_TURN_PUBLIC_IP" // the address browsers reach
	EnvTurnPorts    = "NEWMILL_TURN_PORTS"     // relay ports, "lo-hi"
)

// LegacyEnvKeys is the explicit list of core keys module wiring may read.
// No other core key may pass.
var LegacyEnvKeys = []string{EnvPortalAddr, EnvTurnListen, EnvTurnPublicIP, EnvTurnPorts}

// AddRoutes mounts rs as the module's staff routes.
func AddRoutes(c *module.Context, rs []apihttp.Route) {
	for _, r := range rs {
		c.Deps.Data.Modules = append(c.Deps.Data.Modules, server.ModuleRoute{Pattern: r.Pattern, Handler: r.Handler, MaxBody: r.MaxBody})
	}
}
