// Package nativehook speaks the QHP1 binary wire protocol over named pipes
// (Windows) and Unix domain sockets (Linux) to the lower-layer native MSF
// packet hook running inside QQ NT.
//
// Unlike the legacy upper-layer N-API / JS bridge, this transport carries raw
// QQ SSO/OIDB packets directly without evaluating JavaScript inside QQ's V8
// realm or hooking Electron's wrapper objects.
package nativehook
