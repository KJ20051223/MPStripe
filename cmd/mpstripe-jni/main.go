//go:build android

package main

/*
#include <jni.h>
#include <stdlib.h>

static const char* jstr_to_cstr(JNIEnv* env, jstring s) {
    if (s == NULL) return NULL;
    return (*env)->GetStringUTFChars(env, s, NULL);
}
static void jstr_release(JNIEnv* env, jstring s, const char* cs) {
    if (s != NULL && cs != NULL) {
        (*env)->ReleaseStringUTFChars(env, s, cs);
    }
}
static jstring cstr_to_jstr(JNIEnv* env, const char* cs) {
    return (*env)->NewStringUTF(env, cs ? cs : "");
}
*/
import "C"

import (
	"net"
	"net/http"
	"runtime/debug"
	"sync"
	"unsafe"

	"mpstripe/pkg/manager"
	"mpstripe/pkg/webui"
)

var (
	mu   sync.Mutex
	mgr  *manager.Manager
	ln   net.Listener
	srv  *http.Server
)

//export Java_org_mpstripe_app_NativeCore_start
func Java_org_mpstripe_app_NativeCore_start(env *C.JNIEnv, cls C.jclass, jUI C.jstring, jCfg C.jstring) C.jstring {
	cUI := C.jstr_to_cstr(env, jUI)
	cCfg := C.jstr_to_cstr(env, jCfg)
	uiAddr := C.GoString(cUI)
	cfgPath := C.GoString(cCfg)
	C.jstr_release(env, jUI, cUI)
	C.jstr_release(env, jCfg, cCfg)

	mu.Lock()
	defer mu.Unlock()
	if srv != nil {
		return C.cstr_to_jstr(env, nil)
	}
	debug.SetGCPercent(50)
	debug.SetMemoryLimit(24 << 20)
	m := manager.New(cfgPath)
	if st := m.State(); st.Config.PSK != "" && len(st.Config.Relays) > 0 {
		_ = m.Start()
	}
	l, err := net.Listen("tcp", uiAddr)
	if err != nil {
		m.Stop()
		cs := C.CString(err.Error())
		defer C.free(unsafe.Pointer(cs))
		return C.cstr_to_jstr(env, cs)
	}
	handler := webui.NewHandler(m, webui.Options{
		OnQuit: func() { m.Stop() },
	})
	s := &http.Server{Handler: handler}
	mgr = m
	ln = l
	srv = s
	go func() { _ = s.Serve(l) }()
	return C.cstr_to_jstr(env, nil)
}

//export Java_org_mpstripe_app_NativeCore_reconnect
func Java_org_mpstripe_app_NativeCore_reconnect(env *C.JNIEnv, cls C.jclass) {
	mu.Lock()
	m := mgr
	mu.Unlock()
	if m != nil {
		m.Reconnect()
	}
}

//export Java_org_mpstripe_app_NativeCore_stop
func Java_org_mpstripe_app_NativeCore_stop(env *C.JNIEnv, cls C.jclass) {
	mu.Lock()
	m, s, l := mgr, srv, ln
	mgr, srv, ln = nil, nil, nil
	mu.Unlock()
	if m != nil {
		m.Stop()
	}
	if s != nil {
		_ = s.Close()
	}
	if l != nil {
		_ = l.Close()
	}
}

func main() {}
