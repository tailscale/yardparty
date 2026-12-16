// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build windows

package windesk

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/tailscale/yardparty/rdp"
	"golang.org/x/sys/windows"
)

// This file implements rdp.Authenticator with the Windows SSPI Negotiate
// package, which verifies NLA logons against the local account database
// (or a domain) without the server ever seeing a password hash.

const (
	secpkgCredInbound  = 1
	securityNativeDrep = 0x10

	ascReqReplayDetect    = 0x00000004
	ascReqSequenceDetect  = 0x00000008
	ascReqConfidentiality = 0x00000010
	ascReqAllocateMemory  = 0x00000100
	ascReqIntegrity       = 0x00020000

	secEOK                  = 0
	secIContinueNeeded      = 0x00090312
	secICompleteNeeded      = 0x00090313
	secICompleteAndContinue = 0x00090314
	secELogonDenied         = 0x8009030C

	secbufferEmpty  = 0
	secbufferData   = 1
	secbufferToken  = 2
	secbufferStream = 10

	secpkgAttrSizes = 0
)

type secHandle struct {
	lower, upper uintptr
}

type secBuffer struct {
	cb   uint32
	typ  uint32
	data *byte
}

type secBufferDesc struct {
	version uint32
	count   uint32
	buffers *secBuffer
}

type secPkgContextSizes struct {
	maxToken        uint32
	maxSignature    uint32
	blockSize       uint32
	securityTrailer uint32
}

// SSPI is an rdp.Authenticator backed by the Windows Negotiate package.
type SSPI struct{}

// NewContext implements rdp.Authenticator.
func (SSPI) NewContext() (rdp.SecurityContext, error) {
	pkg, _ := windows.UTF16PtrFromString("Negotiate")
	c := &sspiContext{}
	var expiry int64
	if r := acquireCredentialsHandle(nil, pkg, secpkgCredInbound, 0, 0, 0, 0, &c.cred, &expiry); r != secEOK {
		return nil, fmt.Errorf("AcquireCredentialsHandle: %#x", r)
	}
	c.haveCred = true
	return c, nil
}

type sspiContext struct {
	cred, ctx         secHandle
	haveCred, haveCtx bool
	trailer           uint32
}

func (c *sspiContext) Accept(token []byte) ([]byte, bool, error) {
	in := secBuffer{cb: uint32(len(token)), typ: secbufferToken}
	if len(token) > 0 {
		in.data = &token[0]
	}
	inDesc := secBufferDesc{count: 1, buffers: &in}
	out := secBuffer{typ: secbufferToken}
	outDesc := secBufferDesc{count: 1, buffers: &out}
	var attrs uint32
	var expiry int64
	var ctxIn *secHandle
	if c.haveCtx {
		ctxIn = &c.ctx
	}
	r := acceptSecurityContext(
		&c.cred, ctxIn, &inDesc,
		ascReqAllocateMemory|ascReqConfidentiality|ascReqIntegrity|ascReqReplayDetect|ascReqSequenceDetect,
		securityNativeDrep, &c.ctx, &outDesc, &attrs, &expiry)
	var outTok []byte
	if out.data != nil {
		outTok = append([]byte(nil), unsafe.Slice(out.data, out.cb)...)
		freeContextBuffer(out.data)
		out.data = nil
	}
	switch r {
	case secEOK:
		c.haveCtx = true
		var sz secPkgContextSizes
		if r := queryContextAttributesSizes(&c.ctx, secpkgAttrSizes, &sz); r != secEOK {
			return nil, false, fmt.Errorf("QueryContextAttributes: %#x", r)
		}
		c.trailer = sz.securityTrailer
		return outTok, true, nil
	case secIContinueNeeded:
		c.haveCtx = true
		return outTok, false, nil
	case secICompleteNeeded, secICompleteAndContinue:
		return nil, false, errors.New("AcceptSecurityContext: CompleteAuthToken not supported")
	case secELogonDenied:
		return nil, false, fmt.Errorf("%w: AcceptSecurityContext: SEC_E_LOGON_DENIED", rdp.ErrLogonFailure)
	default:
		return nil, false, fmt.Errorf("AcceptSecurityContext: %#x", r)
	}
}

func (c *sspiContext) Seal(msg []byte) ([]byte, error) {
	tok := make([]byte, c.trailer)
	data := append([]byte(nil), msg...)
	bufs := [2]secBuffer{
		{cb: uint32(len(tok)), typ: secbufferToken},
		{cb: uint32(len(data)), typ: secbufferData},
	}
	if len(tok) > 0 {
		bufs[0].data = &tok[0]
	}
	if len(data) > 0 {
		bufs[1].data = &data[0]
	}
	desc := secBufferDesc{count: 2, buffers: &bufs[0]}
	if r := encryptMessage(&c.ctx, 0, &desc, 0); r != secEOK {
		return nil, fmt.Errorf("EncryptMessage: %#x", r)
	}
	return append(tok[:bufs[0].cb], data[:bufs[1].cb]...), nil
}

func (c *sspiContext) Unseal(msg []byte) ([]byte, error) {
	if len(msg) == 0 {
		return nil, errors.New("empty message")
	}
	buf := append([]byte(nil), msg...)
	bufs := [2]secBuffer{
		{cb: uint32(len(buf)), typ: secbufferStream, data: &buf[0]},
		{typ: secbufferData},
	}
	desc := secBufferDesc{count: 2, buffers: &bufs[0]}
	var qop uint32
	r := decryptMessage(&c.ctx, &desc, 0, &qop)
	if r != secEOK {
		runtime.KeepAlive(buf)
		return nil, fmt.Errorf("DecryptMessage: %#x", r)
	}
	if bufs[1].data == nil {
		runtime.KeepAlive(buf)
		return nil, errors.New("DecryptMessage returned no data")
	}
	// The plaintext is decrypted in place, within buf.
	out := append([]byte(nil), unsafe.Slice(bufs[1].data, bufs[1].cb)...)
	runtime.KeepAlive(buf)
	return out, nil
}

// token returns the Windows access token of the authenticated user.
// The caller must close it.
func (c *sspiContext) token() (windows.Token, error) {
	var t windows.Token
	if r := querySecurityContextToken(&c.ctx, &t); r != secEOK {
		return 0, fmt.Errorf("QuerySecurityContextToken: %#x", r)
	}
	return t, nil
}

func (c *sspiContext) Close() error {
	if c.haveCtx {
		deleteSecurityContext(&c.ctx)
		c.haveCtx = false
	}
	if c.haveCred {
		freeCredentialsHandle(&c.cred)
		c.haveCred = false
	}
	return nil
}
