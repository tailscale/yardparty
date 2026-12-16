// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

package winsvc

//go:generate go run golang.org/x/sys/windows/mkwinsyscall -output zsyscall_windows.go mksyscall.go

//sys setInformationJobObject(job windows.Handle, infoClass uint32, info *windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION, infoLen uint32) (err error) = kernel32.SetInformationJobObject
