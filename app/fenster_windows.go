//go:build windows

package main

// Echtes App-Fenster mit WebView2 (eingebaut in Windows 10/11) – ohne Browser-Leiste.
// Läuft als eigener Prozess: Wenn hier etwas schiefgeht, nimmt die App automatisch den Edge-App-Modus.

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	u32 = syscall.NewLazyDLL("user32.dll")
	k32 = syscall.NewLazyDLL("kernel32.dll")
	o32 = syscall.NewLazyDLL("ole32.dll")
	g32 = syscall.NewLazyDLL("gdi32.dll")
	dwm = syscall.NewLazyDLL("dwmapi.dll")

	pRegisterClassExW   = u32.NewProc("RegisterClassExW")
	pCreateWindowExW    = u32.NewProc("CreateWindowExW")
	pDefWindowProcW     = u32.NewProc("DefWindowProcW")
	pShowWindow         = u32.NewProc("ShowWindow")
	pUpdateWindow       = u32.NewProc("UpdateWindow")
	pGetMessageW        = u32.NewProc("GetMessageW")
	pTranslateMessage   = u32.NewProc("TranslateMessage")
	pDispatchMessageW   = u32.NewProc("DispatchMessageW")
	pPostQuitMessage    = u32.NewProc("PostQuitMessage")
	pPostMessageW       = u32.NewProc("PostMessageW")
	pGetClientRect      = u32.NewProc("GetClientRect")
	pLoadImageW         = u32.NewProc("LoadImageW")
	pLoadCursorW        = u32.NewProc("LoadCursorW")
	pGetSystemMetrics   = u32.NewProc("GetSystemMetrics")
	pSetDpiAwarenessCtx = u32.NewProc("SetProcessDpiAwarenessContext")
	pGetDpiForSystem    = u32.NewProc("GetDpiForSystem")
	pGetModuleHandleW   = k32.NewProc("GetModuleHandleW")
	pCoInitializeEx     = o32.NewProc("CoInitializeEx")
	pCreateSolidBrush   = g32.NewProc("CreateSolidBrush")
	pDwmSetWindowAttrib = dwm.NewProc("DwmSetWindowAttribute")
)

type wndClassEx struct {
	size, style                        uint32
	wndProc                            uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
	iconSm                             uintptr
}

type winMsg struct {
	hwnd           uintptr
	message        uint32
	wParam, lParam uintptr
	time           uint32
	ptX, ptY       int32
	private        uint32
}

type winRect struct{ left, top, right, bottom int32 }

// COM-Objekt: das erste Feld muss der Zeiger auf die Methoden-Tabelle sein.
type comHandler struct{ vtbl *comVtbl }
type comVtbl struct{ queryInterface, addRef, release, invoke uintptr }

var (
	fensterHwnd  uintptr
	wvController uintptr
	wvWebView    uintptr
	fensterAdr   string
	fensterCode  = 0
	envHandler   *comHandler
	ctrlHandler  *comHandler
	behalten     []any // verhindert, dass Go Objekte wegräumt, die Windows noch benutzt
)

func comAufruf(obj uintptr, index int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func neuerHandler(invoke func(this, hr, obj uintptr) uintptr) *comHandler {
	v := &comVtbl{
		queryInterface: syscall.NewCallback(func(this, riid, ppv uintptr) uintptr {
			*(*uintptr)(unsafe.Pointer(ppv)) = this
			return 0
		}),
		addRef:  syscall.NewCallback(func(this uintptr) uintptr { return 1 }),
		release: syscall.NewCallback(func(this uintptr) uintptr { return 1 }),
		invoke:  syscall.NewCallback(invoke),
	}
	h := &comHandler{vtbl: v}
	behalten = append(behalten, v, h)
	return h
}

func groesseAnpassen() {
	if wvController == 0 || fensterHwnd == 0 {
		return
	}
	var r winRect
	pGetClientRect.Call(fensterHwnd, uintptr(unsafe.Pointer(&r)))
	comAufruf(wvController, 6, uintptr(unsafe.Pointer(&r))) // ICoreWebView2Controller::put_Bounds
}

func fensterProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch msg {
	case 0x0005: // WM_SIZE
		groesseAnpassen()
	case 0x0002: // WM_DESTROY
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}

func systemDunkel() bool {
	var k syscall.Handle
	p, _ := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`)
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, p, 0, syscall.KEY_READ, &k) != nil {
		return false
	}
	defer syscall.RegCloseKey(k)
	var wert, typ, laenge uint32 = 1, 0, 4
	n, _ := syscall.UTF16PtrFromString("AppsUseLightTheme")
	if syscall.RegQueryValueEx(k, n, nil, &typ, (*byte)(unsafe.Pointer(&wert)), &laenge) != nil {
		return false
	}
	return wert == 0
}

// webview2Loader besorgt WebView2Loader.dll (einmalig aus dem offiziellen Microsoft-Paket).
func webview2Loader() (string, error) {
	ziel := filepath.Join(toolsDir(), "WebView2Loader.dll")
	if existiert(ziel) {
		return ziel, nil
	}
	tmp := filepath.Join(toolsDir(), "_webview2")
	defer os.RemoveAll(tmp)
	if err := ladeUndEntpacke("https://www.nuget.org/api/v2/package/Microsoft.Web.WebView2", tmp, nil); err != nil {
		return "", err
	}
	var gefunden string
	_ = filepath.WalkDir(tmp, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "WebView2Loader.dll" && filepath.Base(filepath.Dir(p)) != "" &&
			(filepath.Base(filepath.Dir(filepath.Dir(p))) == "win-x64" || filepath.Base(filepath.Dir(p)) == "x64") {
			gefunden = p
		}
		return nil
	})
	if gefunden == "" {
		return "", errors.New("WebView2Loader.dll nicht gefunden")
	}
	if err := kopiere(gefunden, ziel); err != nil {
		return "", err
	}
	return ziel, nil
}

// fensterStarten zeigt die App in einem echten Fenster. Rückgabe: 0 = normal geschlossen.
func fensterStarten(adresse string) int {
	runtime.LockOSThread()
	fensterAdr = adresse
	pSetDpiAwarenessCtx.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
	pCoInitializeEx.Call(0, 2)            // COINIT_APARTMENTTHREADED

	inst, _, _ := pGetModuleHandleW.Call(0)
	icon, _, _ := pLoadImageW.Call(inst, 1, 1, 0, 0, 0x8040) // Symbol aus der .exe
	cursor, _, _ := pLoadCursorW.Call(0, 32512)
	farbe := uintptr(0x00F5F9FA)
	dunkel := systemDunkel()
	if dunkel {
		farbe = 0x00242626
	}
	pinsel, _, _ := pCreateSolidBrush.Call(farbe)
	klasse, _ := syscall.UTF16PtrFromString("KIStudioFenster")
	wc := wndClassEx{wndProc: syscall.NewCallback(fensterProc), instance: inst, icon: icon, cursor: cursor, background: pinsel, className: klasse, iconSm: icon}
	wc.size = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	dpi, _, _ := pGetDpiForSystem.Call()
	if dpi == 0 {
		dpi = 96
	}
	bw, bh := 1280*int(dpi)/96, 860*int(dpi)/96
	sw, _, _ := pGetSystemMetrics.Call(0)
	sh, _, _ := pGetSystemMetrics.Call(1)
	if int(sw) > 0 {
		bw, bh = min(bw, int(sw)-40), min(bh, int(sh)-80)
	}
	x, y := (int(sw)-bw)/2, (int(sh)-bh)/2
	titel, _ := syscall.UTF16PtrFromString("KI-Studio")
	fensterHwnd, _, _ = pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(klasse)), uintptr(unsafe.Pointer(titel)), 0x00CF0000,
		uintptr(x), uintptr(y), uintptr(bw), uintptr(bh), 0, 0, inst, 0)
	if fensterHwnd == 0 {
		return 2
	}
	if dunkel {
		eins := uint32(1)
		pDwmSetWindowAttrib.Call(fensterHwnd, 20, uintptr(unsafe.Pointer(&eins)), 4)
	}
	pShowWindow.Call(fensterHwnd, 5)
	pUpdateWindow.Call(fensterHwnd)

	dll, err := webview2Loader()
	if err != nil {
		return 3
	}
	erstellen := syscall.NewLazyDLL(dll).NewProc("CreateCoreWebView2EnvironmentWithOptions")
	if erstellen.Find() != nil {
		return 3
	}

	ctrlHandler = neuerHandler(func(this, hr, ctrl uintptr) uintptr {
		if int32(hr) != 0 || ctrl == 0 {
			fensterCode = 6
			pPostMessageW.Call(fensterHwnd, 0x0010, 0, 0)
			return 0
		}
		comAufruf(ctrl, 1) // AddRef
		wvController = ctrl
		groesseAnpassen()
		var wv uintptr
		comAufruf(ctrl, 25, uintptr(unsafe.Pointer(&wv))) // get_CoreWebView2
		if wv == 0 {
			fensterCode = 6
			pPostMessageW.Call(fensterHwnd, 0x0010, 0, 0)
			return 0
		}
		comAufruf(wv, 1)
		wvWebView = wv
		u, _ := syscall.UTF16PtrFromString(fensterAdr)
		behalten = append(behalten, u)
		comAufruf(wv, 5, uintptr(unsafe.Pointer(u))) // Navigate
		return 0
	})
	envHandler = neuerHandler(func(this, hr, env uintptr) uintptr {
		if int32(hr) != 0 || env == 0 {
			fensterCode = 5
			pPostMessageW.Call(fensterHwnd, 0x0010, 0, 0)
			return 0
		}
		comAufruf(env, 1)
		comAufruf(env, 3, fensterHwnd, uintptr(unsafe.Pointer(ctrlHandler))) // CreateCoreWebView2Controller
		return 0
	})
	daten, _ := syscall.UTF16PtrFromString(filepath.Join(appDir, "webview"))
	hr, _, _ := erstellen.Call(0, uintptr(unsafe.Pointer(daten)), 0, uintptr(unsafe.Pointer(envHandler)))
	if int32(hr) != 0 {
		return 4
	}

	// Sicherheitsnetz: Wenn nach 40 Sekunden nichts angezeigt wird, Ersatz-Fenster nehmen
	go func() {
		time.Sleep(40 * time.Second)
		if wvWebView == 0 {
			fensterCode = 7
			pPostMessageW.Call(fensterHwnd, 0x0010, 0, 0)
		}
	}()

	var m winMsg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return fensterCode
}
