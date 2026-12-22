// Package foundation provides shared CUE schemas for all Product StackKits.
//
// This package defines the core building blocks that every StackKit extends:
//   - #ProductKitDefinition and #KitSpecBinding: a kit and the StackSpec it accepts
//   - #AppModuleV3: an application, declared once and rendered from that declaration
//   - #ModuleContract and #ServiceDefinition: how a module describes its services
//   - Configuration schemas for security, identity, backup and observability
package foundation
