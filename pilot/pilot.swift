// Owlbright Pilot helper.
//
// A small background program that the Owlbright app starts. It reads the
// accessibility tree of the app you're using, takes screenshots, clicks and
// types, and shows the floating command bar. It talks to Owlbright with one
// JSON object per line: requests on stdin, replies and events on stdout.
//
// Request:  {"id": 1, "cmd": "tree", "args": {...}}
// Reply:    {"id": 1, "ok": true, "result": {...}}  or  {"id": 1, "ok": false, "error": "..."}
// Event:    {"event": "submit", "text": "..."}
//
// It never types into password fields, and every event it posts is tagged so
// its own Escape key presses don't count as "stop".

import ApplicationServices
import AVFoundation
import Carbon.HIToolbox
import Cocoa
import ScreenCaptureKit
import Speech
import Vision

setvbuf(stdout, nil, _IOLBF, 0)
if CommandLine.arguments.contains("--selftest") { runSelfTest() }

// When Owlbright starts this as its own app ("Owlbright Pilot.app"), it
// passes a socket to talk over instead of stdin and stdout. Running as a
// separate app gives Pilot its own permissions, which survive rebuilds of
// Owlbright.
if let i = CommandLine.arguments.firstIndex(of: "--connect"), i + 1 < CommandLine.arguments.count {
    let path = CommandLine.arguments[i + 1]
    let fd = socket(AF_UNIX, SOCK_STREAM, 0)
    var addr = sockaddr_un()
    addr.sun_family = sa_family_t(AF_UNIX)
    let maxLen = MemoryLayout.size(ofValue: addr.sun_path)
    _ = withUnsafeMutablePointer(to: &addr.sun_path) { ptr in
        ptr.withMemoryRebound(to: CChar.self, capacity: maxLen) { strncpy($0, path, maxLen - 1) }
    }
    let ok = withUnsafePointer(to: &addr) { ptr in
        ptr.withMemoryRebound(to: sockaddr.self, capacity: 1) { connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) }
    }
    guard fd >= 0, ok == 0 else { exit(2) }
    dup2(fd, STDIN_FILENO)
    dup2(fd, STDOUT_FILENO)
    close(fd)
}

let ownEventTag: Int64 = 0x0B1B_0B1B

// MARK: - Output

let outLock = NSLock()

func send(_ obj: [String: Any]) {
    guard let data = try? JSONSerialization.data(withJSONObject: obj, options: []),
          var line = String(data: data, encoding: .utf8) else { return }
    line += "\n"
    outLock.lock()
    FileHandle.standardOutput.write(line.data(using: .utf8)!)
    outLock.unlock()
}

func reply(_ id: Any?, _ result: Any) {
    send(["id": id ?? NSNull(), "ok": true, "result": result])
}

func fail(_ id: Any?, _ message: String) {
    send(["id": id ?? NSNull(), "ok": false, "error": message])
}

func emit(_ event: String, _ extra: [String: Any] = [:]) {
    var obj = extra
    obj["event"] = event
    send(obj)
}

struct PilotError: Error {
    let message: String
    init(_ m: String) { message = m }
}

// MARK: - Accessibility helpers

func attr(_ el: AXUIElement, _ name: String) -> CFTypeRef? {
    var value: CFTypeRef?
    let err = AXUIElementCopyAttributeValue(el, name as CFString, &value)
    return err == .success ? value : nil
}

func attrString(_ el: AXUIElement, _ name: String) -> String {
    guard let v = attr(el, name) else { return "" }
    if let s = v as? String { return s }
    if let n = v as? NSNumber { return n.stringValue }
    if let u = v as? URL { return u.absoluteString }
    return ""
}

func attrBool(_ el: AXUIElement, _ name: String) -> Bool? {
    guard let v = attr(el, name) else { return nil }
    if let n = v as? NSNumber { return n.boolValue }
    return nil
}

func frameOf(_ el: AXUIElement) -> CGRect? {
    guard let p = attr(el, kAXPositionAttribute), let s = attr(el, kAXSizeAttribute),
          CFGetTypeID(p) == AXValueGetTypeID(), CFGetTypeID(s) == AXValueGetTypeID() else { return nil }
    var point = CGPoint.zero
    var size = CGSize.zero
    AXValueGetValue(p as! AXValue, .cgPoint, &point)
    AXValueGetValue(s as! AXValue, .cgSize, &size)
    return CGRect(origin: point, size: size)
}

func children(_ el: AXUIElement) -> [AXUIElement] {
    guard let v = attr(el, kAXChildrenAttribute) as? [AXUIElement] else { return [] }
    return v
}

func actions(_ el: AXUIElement) -> [String] {
    var names: CFArray?
    guard AXUIElementCopyActionNames(el, &names) == .success, let list = names as? [String] else { return [] }
    return list
}

func isSettable(_ el: AXUIElement, _ name: String) -> Bool {
    var settable: DarwinBoolean = false
    return AXUIElementIsAttributeSettable(el, name as CFString, &settable) == .success && settable.boolValue
}

func isSecure(_ el: AXUIElement) -> Bool {
    let role = attrString(el, kAXRoleAttribute)
    let sub = attrString(el, kAXSubroleAttribute)
    return sub == "AXSecureTextField" || role == "AXSecureTextField" || Secrets.isSecretField(el)
}

func frontmostApp() -> NSRunningApplication? {
    let f = NSWorkspace.shared.frontmostApplication
    // Pilot's own bar in front: keys go back to the app before it (giveFocusBack).
    if f?.processIdentifier == getpid() {
        var o: NSRunningApplication? = nil
        if Thread.isMainThread { o = lastOtherApp } else { DispatchQueue.main.sync { o = lastOtherApp } }
        if let o = o, !o.isTerminated { return o }
    }
    return f
}

let systemWide = AXUIElementCreateSystemWide()

// Elements from the last tree, so the app can refer to them by number.
var lastElements: [AXUIElement] = []
let elementsLock = NSLock()

func element(_ id: Int) throws -> AXUIElement {
    elementsLock.lock()
    defer { elementsLock.unlock() }
    guard id >= 0, id < lastElements.count else { throw PilotError("element \(id) isn't on screen any more. Look again") }
    return lastElements[id]
}

let interestingRoles: Set<String> = [
    "AXButton", "AXCheckBox", "AXRadioButton", "AXPopUpButton", "AXMenuButton", "AXTextField", "AXTextArea",
    "AXComboBox", "AXSlider", "AXLink", "AXMenuItem", "AXMenuBarItem", "AXDisclosureTriangle", "AXIncrementor",
    "AXSearchField", "AXSecureTextField", "AXTab", "AXCell", "AXRow", "AXColorWell", "AXDateField",
    "AXSegmentedControl", "AXSwitch", "AXToggle", "AXHeading", "AXImage", "AXStaticText", "AXWebArea",
]

func shortRole(_ role: String, _ sub: String) -> String {
    if sub == "AXSecureTextField" { return "password field" }
    if sub == "AXSearchField" { return "search field" }
    if sub == "AXSwitch" { return "switch" }
    if sub == "AXTabButton" { return "tab" }
    var r = role.hasPrefix("AX") ? String(role.dropFirst(2)) : role
    // CamelCase to words: "PopUpButton" -> "pop up button".
    var out = ""
    for ch in r {
        if ch.isUppercase && !out.isEmpty { out += " " }
        out += ch.lowercased()
    }
    r = out
    return r
}

func clip(_ s: String, _ n: Int) -> String {
    let t = s.replacingOccurrences(of: "\n", with: " ").trimmingCharacters(in: .whitespaces)
    return t.count > n ? String(t.prefix(n)) + "…" : t
}

var treeWoken = Set<pid_t>()

// Processes that show macOS permission and password prompts.
let permissionOwners: Set<String> = ["UserNotificationCenter", "SecurityAgent", "CoreServicesUIAgent", "universalAccessAuthWarn", "tccd", "coreautha", "LocalAuthenticationRemoteService"]

// Security software (antivirus, firewalls): its alerts are normal windows,
// so they're reported by owner name whatever their level.
let securityOwnerWords = ["bitdefender", "little snitch", "lulu", "blockblock", "malwarebytes", "sophos", "crowdstrike",
                          "sentinelone", "intego", "virusbarrier", "kaspersky", "mcafee", "norton", "avast", "trend micro", "clamxav", "webroot"]
func isSecurityOwner(_ owner: String) -> Bool {
    let o = owner.lowercased()
    return securityOwnerWords.contains { o.contains($0) }
}

// otherPrompts lists windows from other processes floating over the screen
// at alert or modal level: permission prompts, system alerts, password
// requests. Only the owner's name is read, which needs no extra permission.
func otherPrompts(excluding pid: pid_t) -> [String] {
    guard let info = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] else { return [] }
    let skip: Set<String> = ["Window Server", "Dock", "Control Center", "SystemUIServer", "Notification Center", "Owlbright Pilot",
                             "Spotlight", "TextInputMenuAgent", "Wallpaper", "WindowManager", "Owlbright", "loginwindow", "screencapture",
                             "Screenshot", "Menu Bar", "Siri", "AutoFill"]
    var out: [String] = []
    let me = getpid()
    for w in info {
        let owner = (w[kCGWindowOwnerName as String] as? String) ?? ""
        let opid = (w[kCGWindowOwnerPID as String] as? Int).map { pid_t($0) } ?? 0
        let layer = (w[kCGWindowLayer as String] as? Int) ?? 0
        let alpha = (w[kCGWindowAlpha as String] as? Double) ?? 1
        guard opid != pid, opid != me, alpha > 0.1, !owner.isEmpty, !skip.contains(owner) else { continue }
        // Modal panels (8) and alerts (above), but not the menu bar or the screen saver.
        if (layer >= 8 && layer < 24) || permissionOwners.contains(owner) || isSecurityOwner(owner) {
            if !out.contains(owner) { out.append(owner) }
        }
    }
    return out
}

// tree walks the focused window of the frontmost app (or the given app) and
// returns the elements worth acting on, numbered.
func tree(_ args: [String: Any]) throws -> [String: Any] {
    guard let app = frontmostApp() else { throw PilotError("no app is in front") }
    if let hidden = hiddenTree(app, args) { return hidden }
    let maxNodes = (args["maxNodes"] as? Int) ?? 160
    let pid = app.processIdentifier
    let appEl = AXUIElementCreateApplication(pid)
    AXUIElementSetMessagingTimeout(appEl, 0.8)
    // Chrome, Electron and other Chromium apps only build their tree when asked.
    AXUIElementSetAttributeValue(appEl, "AXManualAccessibility" as CFString, kCFBooleanTrue)
    AXUIElementSetAttributeValue(appEl, "AXEnhancedUserInterface" as CFString, kCFBooleanTrue)
    // The first time, they need a moment to build it (Electron apps answered
    // with 4 elements on the first read and 160 a second later).
    if !treeWoken.contains(pid) {
        treeWoken.insert(pid)
        usleep(500_000)
    }
    let started = Date()

    var roots: [AXUIElement] = []
    var windowTitle = ""
    var windowFrame: CGRect? = nil
    if let w = attr(appEl, kAXFocusedWindowAttribute) {
        let win = w as! AXUIElement
        roots.append(win)
        windowTitle = attrString(win, kAXTitleAttribute)
        windowFrame = frameOf(win)
    } else if let ws = attr(appEl, kAXWindowsAttribute) as? [AXUIElement], let first = ws.first {
        roots.append(first)
        windowTitle = attrString(first, kAXTitleAttribute)
        windowFrame = frameOf(first)
    }
    // Sheets and dialogs show up as children of the window, so they're covered.

    // Candidates are collected first (up to a few times the limit), then the
    // least useful are dropped: list rows and plain text go before buttons
    // and fields, so long lists (mail, chats, files) don't hide the controls.
    var cands: [(el: AXUIElement, n: [String: Any], pri: Int)] = []
    let candCap = maxNodes * 4
    var visited = 0
    var webTop: CGFloat? = nil // top of the page in a browser
    var textCount = 0
    var cellCount = 0
    var hiddenCells = 0
    var focusedID: Int? = nil
    let focusedEl: AXUIElement? = attr(appEl, kAXFocusedUIElementAttribute).map { $0 as! AXUIElement }

    // Web pages put dialogs (Gmail's compose window, cookie banners, sign-in
    // pop-ups) at the end of the page, so in screen order they were the first
    // to be dropped. Everything inside one ranks ahead of the page behind it.
    let dialogSubroles: Set<String> = ["AXApplicationDialog", "AXApplicationAlertDialog", "AXDialog", "AXSystemDialog"]
    let dialogControlRoles: Set<String> = ["AXButton", "AXPopUpButton", "AXMenuButton", "AXTextField", "AXTextArea", "AXComboBox",
                                           "AXCheckBox", "AXRadioButton", "AXLink", "AXHeading", "AXSearchField", "AXSlider", "AXTab"]
    var dialogRoots: [String] = []
    func walk(_ el: AXUIElement, _ depth: Int, _ inDialogIn: Bool = false) {
        if cands.count >= candCap || depth > 40 || visited > 5000 || Date().timeIntervalSince(started) > 2.5 { return }
        visited += 1
        let role = attrString(el, kAXRoleAttribute)
        // Empty spreadsheet cells are by far the most common element in a
        // grid (1,700 in one Excel window): skip them after reading only
        // their value and whether they hold anything.
        if role == "AXCell" && attrString(el, kAXValueAttribute).isEmpty {
            var n: CFIndex = 0
            AXUIElementGetAttributeValueCount(el, kAXChildrenAttribute as CFString, &n)
            if n == 0 && !(focusedEl.map { CFEqual($0, el) } ?? false) {
                hiddenCells += 1
                return
            }
        }
        let sub = attrString(el, kAXSubroleAttribute)
        let frame = frameOf(el)
        var inDialog = inDialogIn
        if !inDialog && (dialogSubroles.contains(sub) || role == "AXSheet"
            || (role == "AXGroup" && attrString(el, kAXRoleDescriptionAttribute).lowercased().hasSuffix("dialog"))) {
            // A real pop-up covers part of the window. Gmail also marks a
            // wrapper around the whole page as a dialog; that one doesn't count.
            if let f = frame, let wf = windowFrame, wf.width > 0, wf.height > 0 {
                inDialog = f.width * f.height < 0.6 * wf.width * wf.height
            } else {
                inDialog = role == "AXSheet"
            }
            if inDialog, dialogRoots.count < 20 {
                let fs = frame.map { "\(Int($0.origin.x)),\(Int($0.origin.y)) \(Int($0.width))x\(Int($0.height))" } ?? "no frame"
                dialogRoots.append("\(role)/\(sub)/\(attrString(el, kAXRoleDescriptionAttribute)) depth \(depth) \(fs)")
            }
        }
        // Skip things scrolled far outside the window.
        if let f = frame, let wf = windowFrame, f.width > 0, f.height > 0,
           !f.intersects(wf.insetBy(dx: -4, dy: -4)) {
            return
        }
        let acts = actions(el)
        let title = attrString(el, kAXTitleAttribute)
        let desc = attrString(el, kAXDescriptionAttribute)
        let help = attrString(el, kAXHelpAttribute)
        let placeholder = attrString(el, "AXPlaceholderValue")
        var value = attrString(el, kAXValueAttribute)
        let secure = isSecure(el)
        if secure { value = value.isEmpty ? "" : "(hidden)" }
        let label = [title, desc].first(where: { !$0.isEmpty }) ?? ""
        let actionable = acts.contains(kAXPressAction) || acts.contains("AXConfirm") || acts.contains("AXPick")
            || isSettable(el, kAXValueAttribute) || role == "AXTextField" || role == "AXTextArea"
        let textual = (role == "AXStaticText" && !value.isEmpty) || role == "AXHeading"
        var keep = (interestingRoles.contains(role) && (actionable || textual || !label.isEmpty)) || (actionable && !label.isEmpty)
        // Spreadsheet grids have hundreds of cells and would crowd out every
        // button: list only cells with something in them (plus the focused
        // and selected ones), and not too many of those.
        if keep && role == "AXCell" {
            let isFocused = focusedEl.map { CFEqual($0, el) } ?? false
            if !isFocused && attrBool(el, kAXSelectedAttribute) != true && (value.isEmpty || cellCount >= 60) {
                keep = false
                hiddenCells += 1
            } else {
                cellCount += 1
            }
        }
        // Plain text is useful context but crowds out controls; keep some.
        if keep && !actionable && (role == "AXStaticText" || role == "AXImage") {
            textCount += 1
            if textCount > 40 { keep = false }
        }
        if role == "AXWebArea", webTop == nil, let f = frame, f.height > 100 { webTop = f.minY }
        if keep && !(role == "AXImage" && label.isEmpty && !actionable) && role != "AXWebArea" {
            var n: [String: Any] = ["role": shortRole(role, sub), "depth": depth]
            if !label.isEmpty { n["label"] = clip(label, 80) }
            if !value.isEmpty && value != label { n["value"] = clip(value, role == "AXStaticText" ? 100 : 80) }
            if !placeholder.isEmpty { n["placeholder"] = clip(placeholder, 60) }
            if !help.isEmpty && label.isEmpty { n["help"] = clip(help, 60) }
            if let f = frame { n["frame"] = [Int(f.origin.x), Int(f.origin.y), Int(f.width), Int(f.height)] }
            if attrBool(el, kAXEnabledAttribute) == false { n["disabled"] = true }
            if secure { n["secure"] = true }
            var pri = 1
            switch role {
            case "AXRow", "AXCell", "AXOutline", "AXColumn": pri = 3
            case "AXStaticText", "AXImage": pri = 4
            case "AXHeading": pri = 2
            default: pri = actionable ? 1 : 2
            }
            if let fe = focusedEl, CFEqual(fe, el) { n["focused"] = true; pri = 0 }
            if attrBool(el, kAXSelectedAttribute) == true { n["selected"] = true; pri = min(pri, 1) }
            if role == "AXSheet" || sub == "AXDialog" || sub == "AXSystemDialog" { pri = 0 }
            if inDialog {
                // Only its controls and headings jump ahead; text and rows
                // (a signature, a quoted message) rank as usual.
                // (Text inside an editable message body reports as settable,
                // so it's the role that decides, not being actionable.)
                if dialogControlRoles.contains(role) { pri = 0 }
                n["inDialog"] = true
            }
            cands.append((el, n, pri))
        }
        for c in children(el) { walk(c, depth + 1, inDialog) }
    }
    for r in roots { walk(r, 0) }

    var dropped: [String: Int] = [:]
    // In a browser, the bookmarks bar, extension buttons and account menu sit
    // above the page and cost about 30 lines on every step. Keep only the
    // tabs, the address bar and the navigation buttons up there.
    let browsers: Set<String> = ["com.google.Chrome", "com.apple.Safari", "com.brave.Browser", "com.microsoft.edgemac",
                                 "company.thebrowser.Browser", "org.mozilla.firefox", "com.operasoftware.Opera", "com.vivaldi.Vivaldi"]
    if let top = webTop, browsers.contains(app.bundleIdentifier ?? "") {
        let navLabels: Set<String> = ["back", "forward", "reload", "new tab", "stop", "close", "home"]
        cands = cands.filter { c in
            guard let fr = c.n["frame"] as? [Int], fr.count == 4 else { return true }
            if CGFloat(fr[1]) >= top - 1 || c.pri == 0 { return true }
            let role = (c.n["role"] as? String) ?? ""
            let label = ((c.n["label"] as? String) ?? "").lowercased()
            if role == "tab" || role == "text field" || role == "search field" || navLabels.contains(label) || label.hasPrefix("close") { return true }
            dropped["browser", default: 0] += 1
            return false
        }
    }
    // Keep the most useful maxNodes, in screen order.
    var keepIdx = Array(cands.indices)
    if cands.count > maxNodes {
        let ranked = cands.indices.sorted { (cands[$0].pri, $0) < (cands[$1].pri, $1) }
        keepIdx = Array(ranked.prefix(maxNodes)).sorted()
        let kept = Set(keepIdx)
        for i in cands.indices where !kept.contains(i) {
            let kind = cands[i].pri >= 4 ? "text" : cands[i].pri == 3 ? "rows" : "controls"
            dropped[kind, default: 0] += 1
        }
    }
    var nodes: [[String: Any]] = []
    var refs: [AXUIElement] = []
    for i in keepIdx {
        var n = cands[i].n
        n["id"] = refs.count
        if n["focused"] != nil { focusedID = refs.count }
        refs.append(cands[i].el)
        nodes.append(n)
    }

    // A sheet or dialog in front of the window.
    var modal: [String: Any]? = nil
    if let w = roots.first {
        // On macOS 27 an open sheet is reported as the focused window itself
        // (role AXSheet); older versions list it as a child of the window.
        let wrole = attrString(w, kAXRoleAttribute)
        let sheets = children(w).filter { attrString($0, kAXRoleAttribute) == "AXSheet" }
        let wsub = attrString(w, kAXSubroleAttribute)
        let panelTitle = windowTitle.range(of: #"^(Open|Save|Save As|Export|Export As|Print|Choose|Rename|Duplicate)\b"#, options: .regularExpression) != nil
        if wrole == "AXSheet" {
            let parent = ((attr(appEl, kAXWindowsAttribute) as? [AXUIElement]) ?? []).first.map { attrString($0, kAXTitleAttribute) } ?? ""
            modal = ["kind": "sheet", "title": clip(parent, 80)]
        } else if let sh = sheets.first {
            modal = ["kind": "sheet", "title": clip(attrString(sh, kAXTitleAttribute), 80)]
        } else if wsub == "AXDialog" || wsub == "AXSystemDialog" || attrBool(w, "AXModal") == true || panelTitle {
            modal = ["kind": "dialog", "title": clip(windowTitle, 80)]
        }
    }

    elementsLock.lock()
    lastElements = refs
    elementsLock.unlock()

    var result: [String: Any] = [
        "app": app.localizedName ?? "", "bundleId": app.bundleIdentifier ?? "", "pid": Int(pid),
        "window": windowTitle, "nodes": nodes, "truncated": cands.count >= candCap || visited > 5000, "hiddenCells": hiddenCells,
        "dropped": dropped, "prompts": otherPrompts(excluding: pid),
        "visited": visited, "ms": Int(Date().timeIntervalSince(started) * 1000),
    ]
    if let wf = windowFrame { result["windowFrame"] = [Int(wf.origin.x), Int(wf.origin.y), Int(wf.width), Int(wf.height)] }
    if let f = focusedID { result["focused"] = f }
    if let m = modal { result["modal"] = m }
    if args["debug"] as? Bool == true, let w = roots.first {
        result["debugWindow"] = [attrString(w, kAXRoleAttribute), attrString(w, kAXSubroleAttribute), attrString(w, kAXTitleAttribute),
                                 String(describing: attrBool(w, "AXModal"))]
        result["debugDialogs"] = dialogRoots
        result["debugChildren"] = children(w).map { attrString($0, kAXRoleAttribute) + "/" + attrString($0, kAXSubroleAttribute) }
        result["debugWindows"] = ((attr(appEl, kAXWindowsAttribute) as? [AXUIElement]) ?? []).map {
            attrString($0, kAXRoleAttribute) + "/" + attrString($0, kAXSubroleAttribute) + "/" + attrString($0, kAXTitleAttribute) + "/modal=" + String(describing: attrBool($0, "AXModal"))
        }
    }
    result["secureInput"] = IsSecureEventInputEnabled()
    return result
}

// MARK: - Input

func post(_ ev: CGEvent?) {
    guard let ev = ev else { return }
    ev.setIntegerValueField(.eventSourceUserData, value: ownEventTag)
    ev.post(tap: .cghidEventTap)
}

func click(at p: CGPoint, button: String = "left", count: Int = 1) {
    let (down, up, btn): (CGEventType, CGEventType, CGMouseButton) = {
        switch button {
        case "right": return (.rightMouseDown, .rightMouseUp, .right)
        default: return (.leftMouseDown, .leftMouseUp, .left)
        }
    }()
    post(CGEvent(mouseEventSource: nil, mouseType: .mouseMoved, mouseCursorPosition: p, mouseButton: btn))
    usleep(30_000)
    for i in 1...max(1, min(count, 3)) {
        let d = CGEvent(mouseEventSource: nil, mouseType: down, mouseCursorPosition: p, mouseButton: btn)
        d?.setIntegerValueField(.mouseEventClickState, value: Int64(i))
        post(d)
        usleep(20_000)
        let u = CGEvent(mouseEventSource: nil, mouseType: up, mouseCursorPosition: p, mouseButton: btn)
        u?.setIntegerValueField(.mouseEventClickState, value: Int64(i))
        post(u)
        usleep(40_000)
    }
}

// glide moves the pointer to b in steps, each event carrying how far it
// moved, like a real mouse. Web pages ignored a single jump (no hover).
func glide(to b: CGPoint, type: CGEventType = .mouseMoved, steps: Int = 12, pause: useconds_t = 12_000) {
    let a = CGEvent(source: nil)?.location ?? b
    var last = a
    for i in 1...steps {
        let t = CGFloat(i) / CGFloat(steps)
        let p = CGPoint(x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t)
        let ev = CGEvent(mouseEventSource: nil, mouseType: type, mouseCursorPosition: p, mouseButton: .left)
        ev?.setIntegerValueField(.mouseEventDeltaX, value: Int64((p.x - last.x).rounded()))
        ev?.setIntegerValueField(.mouseEventDeltaY, value: Int64((p.y - last.y).rounded()))
        post(ev)
        last = p
        usleep(pause)
    }
}

// drag presses at one point, moves in steps and lets go at another, so apps
// and web pages see a real drag (Chrome starts a drag only after a small
// first movement).
func drag(from a: CGPoint, to b: CGPoint) {
    glide(to: a)
    usleep(80_000)
    post(CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown, mouseCursorPosition: a, mouseButton: .left))
    usleep(200_000)
    glide(to: CGPoint(x: a.x + 6, y: a.y + 6), type: .leftMouseDragged, steps: 3, pause: 40_000)
    usleep(100_000)
    glide(to: b, type: .leftMouseDragged, steps: 25, pause: 16_000)
    usleep(200_000)
    post(CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: b, mouseButton: .left))
}

func focusedIsSecure() -> Bool {
    if IsSecureEventInputEnabled() { return true }
    guard let f = attr(systemWide, kAXFocusedUIElementAttribute) else { return false }
    return isSecure(f as! AXUIElement)
}

func typeText(_ text: String, realKeys: Bool = false) throws {
    if focusedIsSecure() { throw PilotError("the focused field is a password field. Owlbright never types passwords; ask the user to type it") }
    // In spreadsheets a typed Tab or newline character doesn't move to the
    // next cell; real Tab and Return key presses do.
    if realKeys && text.contains(where: { $0 == "\t" || $0 == "\n" }) {
        var seg = ""
        for ch in text {
            if ch == "\t" || ch == "\n" {
                if !seg.isEmpty { try typeText(seg) }
                seg = ""
                usleep(30_000)
                try pressKeys(ch == "\t" ? "tab" : "return")
                usleep(60_000)
            } else {
                seg.append(ch)
            }
        }
        if !seg.isEmpty { try typeText(seg) }
        return
    }
    let src = CGEventSource(stateID: .hidSystemState)
    // Type like a keyboard: each character as the key that makes it in the
    // current layout. Chrome ignored injected text right after a click but
    // took real key presses. Characters with no key (emoji, other scripts)
    // are injected one by one.
    let map = layoutKeys()
    let mark = FocusMark.now()
    let total = text.count
    var typed = 0
    if !map.isEmpty {
        for ch in text {
            if typed > 0 && typed % 20 == 0 { try mark.check(typed: typed, of: total) }
            typed += 1
            if let (code, shift) = map[ch] {
                let d = CGEvent(keyboardEventSource: src, virtualKey: code, keyDown: true)
                let u = CGEvent(keyboardEventSource: src, virtualKey: code, keyDown: false)
                // Set the flags every time: the event source remembers the last
                // ones, so one capital letter made the rest capital too.
                let fl: CGEventFlags = shift ? .maskShift : []
                d?.flags = fl; u?.flags = fl
                post(d); post(u)
            } else {
                let units = Array(String(ch).utf16)
                let d = CGEvent(keyboardEventSource: src, virtualKey: 0, keyDown: true)
                d?.keyboardSetUnicodeString(stringLength: units.count, unicodeString: units)
                let u = CGEvent(keyboardEventSource: src, virtualKey: 0, keyDown: false)
                u?.keyboardSetUnicodeString(stringLength: units.count, unicodeString: units)
                post(d); post(u)
            }
            usleep(4_000)
        }
        return
    }
    var units = Array(text.utf16)
    let unitTotal = units.count
    while !units.isEmpty {
        if units.count < unitTotal { try mark.check(typed: unitTotal - units.count, of: unitTotal) }
        let chunk = Array(units.prefix(16))
        units.removeFirst(chunk.count)
        let down = CGEvent(keyboardEventSource: src, virtualKey: 0, keyDown: true)
        down?.keyboardSetUnicodeString(stringLength: chunk.count, unicodeString: chunk)
        post(down)
        let up = CGEvent(keyboardEventSource: src, virtualKey: 0, keyDown: false)
        up?.keyboardSetUnicodeString(stringLength: chunk.count, unicodeString: chunk)
        post(up)
        usleep(8_000)
    }
}

// layoutKeys maps each character the current keyboard layout can type
// without dead keys to its key code and whether Shift is needed. Read each
// time, so a layout switch is picked up. The input source calls must run on
// the main thread: on macOS 27 they crash (a libdispatch assertion) when
// called from the request queue.
func layoutKeys() -> [Character: (CGKeyCode, Bool)] {
    if Thread.isMainThread { return readLayoutKeys() }
    var map: [Character: (CGKeyCode, Bool)] = [:]
    DispatchQueue.main.sync { map = readLayoutKeys() }
    return map
}

private func readLayoutKeys() -> [Character: (CGKeyCode, Bool)] {
    guard let src = TISCopyCurrentKeyboardLayoutInputSource()?.takeRetainedValue(),
          let ptr = TISGetInputSourceProperty(src, kTISPropertyUnicodeKeyLayoutData) else { return [:] }
    let data = Unmanaged<CFData>.fromOpaque(ptr).takeUnretainedValue() as Data
    var map: [Character: (CGKeyCode, Bool)] = [:]
    // Keypad keys (65 to 92) type digits too; the main keys are preferred.
    let codes = Array(0..<65) + Array(93..<128)
    data.withUnsafeBytes { (raw: UnsafeRawBufferPointer) in
        guard let base = raw.baseAddress else { return }
        let layout = base.assumingMemoryBound(to: UCKeyboardLayout.self)
        for shift in [false, true] {
            for code in codes {
                var dead: UInt32 = 0
                var len = 0
                var chars = [UniChar](repeating: 0, count: 4)
                let mods: UInt32 = shift ? UInt32((shiftKey >> 8) & 0xFF) : 0
                let st = UCKeyTranslate(layout, UInt16(code), UInt16(kUCKeyActionDown), mods, UInt32(LMGetKbdType()),
                                        OptionBits(kUCKeyTranslateNoDeadKeysBit), &dead, 4, &len, &chars)
                guard st == noErr, len == 1, chars[0] >= 0x20, chars[0] != 0x7f else { continue }
                if let ch = String(utf16CodeUnits: chars, count: 1).first, map[ch] == nil { map[ch] = (CGKeyCode(code), shift) }
            }
        }
    }
    return map
}

let keyCodes: [String: Int] = [
    "a": kVK_ANSI_A, "b": kVK_ANSI_B, "c": kVK_ANSI_C, "d": kVK_ANSI_D, "e": kVK_ANSI_E, "f": kVK_ANSI_F,
    "g": kVK_ANSI_G, "h": kVK_ANSI_H, "i": kVK_ANSI_I, "j": kVK_ANSI_J, "k": kVK_ANSI_K, "l": kVK_ANSI_L,
    "m": kVK_ANSI_M, "n": kVK_ANSI_N, "o": kVK_ANSI_O, "p": kVK_ANSI_P, "q": kVK_ANSI_Q, "r": kVK_ANSI_R,
    "s": kVK_ANSI_S, "t": kVK_ANSI_T, "u": kVK_ANSI_U, "v": kVK_ANSI_V, "w": kVK_ANSI_W, "x": kVK_ANSI_X,
    "y": kVK_ANSI_Y, "z": kVK_ANSI_Z,
    "0": kVK_ANSI_0, "1": kVK_ANSI_1, "2": kVK_ANSI_2, "3": kVK_ANSI_3, "4": kVK_ANSI_4,
    "5": kVK_ANSI_5, "6": kVK_ANSI_6, "7": kVK_ANSI_7, "8": kVK_ANSI_8, "9": kVK_ANSI_9,
    "return": kVK_Return, "enter": kVK_Return, "tab": kVK_Tab, "space": kVK_Space, "delete": kVK_Delete,
    "backspace": kVK_Delete, "forwarddelete": kVK_ForwardDelete, "escape": kVK_Escape, "esc": kVK_Escape,
    "left": kVK_LeftArrow, "right": kVK_RightArrow, "up": kVK_UpArrow, "down": kVK_DownArrow,
    "home": kVK_Home, "end": kVK_End, "pageup": kVK_PageUp, "pagedown": kVK_PageDown,
    "f1": kVK_F1, "f2": kVK_F2, "f3": kVK_F3, "f4": kVK_F4, "f5": kVK_F5, "f6": kVK_F6,
    "f7": kVK_F7, "f8": kVK_F8, "f9": kVK_F9, "f10": kVK_F10, "f11": kVK_F11, "f12": kVK_F12,
    "-": kVK_ANSI_Minus, "=": kVK_ANSI_Equal, "[": kVK_ANSI_LeftBracket, "]": kVK_ANSI_RightBracket,
    ";": kVK_ANSI_Semicolon, "'": kVK_ANSI_Quote, ",": kVK_ANSI_Comma, ".": kVK_ANSI_Period,
    "/": kVK_ANSI_Slash, "\\": kVK_ANSI_Backslash, "`": kVK_ANSI_Grave,
]

func pressKeys(_ combo: String) throws {
    let parts = combo.lowercased().split(separator: "+").map { $0.trimmingCharacters(in: .whitespaces) }
    var flags = CGEventFlags()
    var key: String? = nil
    for p in parts {
        switch p {
        case "cmd", "command", "meta", "super": flags.insert(.maskCommand)
        case "shift": flags.insert(.maskShift)
        case "alt", "option", "opt": flags.insert(.maskAlternate)
        case "ctrl", "control": flags.insert(.maskControl)
        case "fn": flags.insert(.maskSecondaryFn)
        default: key = p
        }
    }
    guard let k = key else { throw PilotError("unknown key \"\(combo)\"") }
    var code: Int
    if k.count == 1, let ch = k.first, let (c, _) = layoutKeys()[ch] {
        // The key that types this letter in the user's layout: on AZERTY the
        // US "A" key is Q, so cmd+a by US key code would be cmd+Q.
        code = Int(c)
    } else if let c = keyCodes[k] {
        code = c
    } else {
        throw PilotError("unknown key \"\(combo)\"")
    }
    let src = CGEventSource(stateID: .hidSystemState)
    let down = CGEvent(keyboardEventSource: src, virtualKey: CGKeyCode(code), keyDown: true)
    down?.flags = flags
    post(down)
    usleep(15_000)
    let up = CGEvent(keyboardEventSource: src, virtualKey: CGKeyCode(code), keyDown: false)
    up?.flags = flags
    post(up)
}

func scroll(dx: Int, dy: Int, at p: CGPoint?) {
    if let p = p { post(CGEvent(mouseEventSource: nil, mouseType: .mouseMoved, mouseCursorPosition: p, mouseButton: .left)) }
    post(CGEvent(scrollWheelEvent2Source: nil, units: .line, wheelCount: 2, wheel1: Int32(dy), wheel2: Int32(dx), wheel3: 0))
}

func center(_ f: CGRect) -> CGPoint { CGPoint(x: f.midX, y: f.midY) }

func describe(_ el: AXUIElement) -> [String: Any] {
    let role = attrString(el, kAXRoleAttribute)
    let sub = attrString(el, kAXSubroleAttribute)
    var d: [String: Any] = ["role": shortRole(role, sub)]
    let label = [attrString(el, kAXTitleAttribute), attrString(el, kAXDescriptionAttribute)].first(where: { !$0.isEmpty }) ?? ""
    if !label.isEmpty { d["label"] = clip(label, 80) }
    if isSecure(el) {
        d["secure"] = true
    } else if let v = attr(el, kAXValueAttribute) as? String {
        d["value"] = clip(v, 400)
    }
    var pid: pid_t = 0
    if AXUIElementGetPid(el, &pid) == .success, let app = NSRunningApplication(processIdentifier: pid) {
        d["app"] = app.localizedName ?? ""
    }
    return d
}

func press(_ id: Int) throws -> [String: Any] {
    let el = try element(id)
    let acts = actions(el)
    for a in [kAXPressAction, "AXConfirm", "AXPick"] where acts.contains(a) {
        if AXUIElementPerformAction(el, a as CFString) == .success { return ["via": "accessibility"] }
    }
    guard let f = frameOf(el), f.width > 0 else { throw PilotError("element \(id) can't be pressed and has no position") }
    click(at: center(f))
    return ["via": "click"]
}

func setText(_ id: Int, _ text: String) throws -> [String: Any] {
    let el = try element(id)
    if isSecure(el) { throw PilotError("that is a password field. Owlbright never types passwords; ask the user to type it") }
    AXUIElementSetAttributeValue(el, kAXFocusedAttribute as CFString, kCFBooleanTrue)
    usleep(60_000)
    if isSettable(el, kAXValueAttribute),
       AXUIElementSetAttributeValue(el, kAXValueAttribute as CFString, text as CFTypeRef) == .success {
        // Some fields accept the value but ignore it; check.
        if attrString(el, kAXValueAttribute) == text { return ["via": "accessibility"] }
    }
    if let f = frameOf(el), f.width > 0 { click(at: center(f)); usleep(80_000) }
    try pressKeys("cmd+a")
    usleep(30_000)
    try typeText(text)
    return ["via": "keyboard"]
}

// MARK: - Screenshots

func displayFor(point: CGPoint) -> CGDirectDisplayID {
    var ids = [CGDirectDisplayID](repeating: 0, count: 4)
    var count: UInt32 = 0
    if CGGetDisplaysWithPoint(point, 4, &ids, &count) == .success, count > 0 { return ids[0] }
    return CGMainDisplayID()
}

func screenshot(_ args: [String: Any], _ done: @escaping (Result<[String: Any], PilotError>) -> Void) {
    guard CGPreflightScreenCaptureAccess() else {
        done(.failure(PilotError("Owlbright Pilot doesn't have Screen Recording permission. Turn it on in System Settings → Privacy & Security → Screen & System Audio Recording")))
        return
    }
    let path = (args["path"] as? String) ?? NSTemporaryDirectory() + "owlbright-shot.jpg"
    let maxWidth = (args["maxWidth"] as? Int) ?? 1280
    // The display holding the focused window, or the main display.
    var anchor = CGPoint(x: CGDisplayBounds(CGMainDisplayID()).midX, y: CGDisplayBounds(CGMainDisplayID()).midY)
    if let app = frontmostApp() {
        let appEl = AXUIElementCreateApplication(app.processIdentifier)
        if let w = attr(appEl, kAXFocusedWindowAttribute), let f = frameOf(w as! AXUIElement) { anchor = center(f) }
    }
    let displayID = displayFor(point: anchor)
    let bounds = CGDisplayBounds(displayID)
    let (secrets, secretHidden) = secureRectsChecked()
    if secretHidden {
        done(.failure(PilotError("no screenshot: a password or code field has the keyboard and its place on screen is unknown, so nothing was captured. Use the element list, or ask the user")))
        return
    }
    Task {
        do {
            let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
            guard let display = content.displays.first(where: { $0.displayID == displayID }) ?? content.displays.first else {
                done(.failure(PilotError("no display to capture")))
                return
            }
            let filter = captureFilter(content, display, args)
            let config = SCStreamConfiguration()
            let w = min(maxWidth, Int(bounds.width * 2))
            config.width = w
            config.height = Int(Double(w) * Double(bounds.height) / Double(bounds.width))
            config.showsCursor = true
            let image = blackOut(try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config), secrets, area: bounds)
            steady.setShot(image, bounds)
            let rep = NSBitmapImageRep(cgImage: image)
            guard let data = rep.representation(using: .jpeg, properties: [.compressionFactor: 0.72]) else {
                done(.failure(PilotError("couldn't encode the screenshot")))
                return
            }
            try data.write(to: URL(fileURLWithPath: path))
            done(.success([
                "path": path, "width": image.width, "height": image.height,
                "display": [Int(bounds.origin.x), Int(bounds.origin.y), Int(bounds.width), Int(bounds.height)],
            ]))
        } catch {
            done(.failure(PilotError("screenshot failed: \(error.localizedDescription)")))
        }
    }
}

// MARK: - On-screen marker
//
// A see-through window over each screen that ignores the mouse. It shows a
// ring where Pilot is about to click, a pointer with a note in "show me"
// mode, and a soft border while Pilot is in control.

final class OverlayView: NSView {
    override var isFlipped: Bool { true }
}

final class Overlay {
    var windows: [(NSWindow, NSScreen)] = []
    var marks: [CALayer] = []
    var borderOn = false
    let purple = Owl.purple

    init() {
        rebuild()
        NotificationCenter.default.addObserver(forName: NSApplication.didChangeScreenParametersNotification, object: nil, queue: .main) { [weak self] _ in
            self?.rebuild()
        }
    }

    func rebuild() {
        for (w, _) in windows { w.orderOut(nil) }
        windows = []
        marks = []
        for screen in NSScreen.screens {
            let w = NSWindow(contentRect: screen.frame, styleMask: [.borderless], backing: .buffered, defer: false)
            w.level = NSWindow.Level(rawValue: NSWindow.Level.statusBar.rawValue + 1)
            w.backgroundColor = .clear
            w.isOpaque = false
            w.hasShadow = false
            w.ignoresMouseEvents = true
            w.collectionBehavior = [.canJoinAllSpaces, .stationary, .fullScreenAuxiliary, .ignoresCycle]
            w.setAccessibilityElement(false)
            let v = OverlayView(frame: NSRect(origin: .zero, size: screen.frame.size))
            v.wantsLayer = true
            v.setAccessibilityElement(false)
            w.contentView = v
            w.setFrame(screen.frame, display: false)
            windows.append((w, screen))
        }
        border(borderOn)
    }

    // Screen points from the accessibility API have their origin at the top
    // left of the main display; Cocoa's is at the bottom left.
    func locate(_ p: CGPoint) -> (NSWindow, CGPoint)? {
        guard let mainH = NSScreen.screens.first?.frame.height else { return nil }
        let cocoa = CGPoint(x: p.x, y: mainH - p.y)
        for (w, screen) in windows where screen.frame.contains(cocoa) {
            let local = CGPoint(x: cocoa.x - screen.frame.minX, y: screen.frame.maxY - cocoa.y)
            return (w, local)
        }
        return nil
    }

    // Where the last ring is, in Cocoa screen coordinates, so the approval
    // card can sit beside it.
    var lastPoint: CGPoint? = nil

    func pulse() {
        guard let ring = marks.first else { return }
        let a = CABasicAnimation(keyPath: "transform.scale")
        a.fromValue = 1.0
        a.toValue = 1.3
        a.duration = 0.7
        a.autoreverses = true
        a.repeatCount = .infinity
        ring.add(a, forKey: "pulse")
    }

    func stopPulse() { marks.first?.removeAnimation(forKey: "pulse") }

    func clear() {
        for m in marks { m.removeFromSuperlayer() }
        marks = []
        lastPoint = nil
        for (w, _) in windows where !borderOn { w.orderOut(nil) }
    }

    func mark(at p: CGPoint, label: String, kind: String) {
        clear()
        guard let (w, local) = locate(p), let root = w.contentView?.layer else { return }
        if let mainH = NSScreen.screens.first?.frame.height { lastPoint = CGPoint(x: p.x, y: mainH - p.y) }
        w.orderFrontRegardless()
        let r: CGFloat = kind == "point" ? 26 : 20
        let ring = CAShapeLayer()
        ring.path = CGPath(ellipseIn: CGRect(x: -r, y: -r, width: r * 2, height: r * 2), transform: nil)
        ring.position = local
        ring.fillColor = purple.withAlphaComponent(0.18).cgColor
        ring.strokeColor = purple.cgColor
        ring.lineWidth = 3
        ring.shadowColor = NSColor.black.cgColor
        ring.shadowOpacity = 0.25
        ring.shadowRadius = 4
        ring.shadowOffset = .zero
        root.addSublayer(ring)
        marks.append(ring)
        let grow = CABasicAnimation(keyPath: "transform.scale")
        grow.fromValue = 1.8
        grow.toValue = 1.0
        grow.duration = 0.22
        grow.timingFunction = CAMediaTimingFunction(name: .easeOut)
        ring.add(grow, forKey: "in")
        if kind == "point" {
            let pulse = CABasicAnimation(keyPath: "transform.scale")
            pulse.fromValue = 1.0
            pulse.toValue = 1.25
            pulse.duration = 0.7
            pulse.autoreverses = true
            pulse.repeatCount = .infinity
            pulse.beginTime = CACurrentMediaTime() + 0.25
            ring.add(pulse, forKey: "pulse")
        }
        if !label.isEmpty {
            let text = CATextLayer()
            text.string = label
            text.font = NSFont.systemFont(ofSize: 13, weight: .semibold)
            text.fontSize = 13
            text.foregroundColor = NSColor.white.cgColor
            text.backgroundColor = purple.cgColor
            text.cornerRadius = 7
            text.alignmentMode = .left
            text.contentsScale = w.backingScaleFactor
            text.isWrapped = true
            let maxW: CGFloat = 300
            let attr = NSAttributedString(string: label, attributes: [.font: NSFont.systemFont(ofSize: 13, weight: .semibold)])
            let size = attr.boundingRect(with: NSSize(width: maxW - 16, height: 200), options: [.usesLineFragmentOrigin]).size
            let box = CGSize(width: ceil(size.width) + 16, height: ceil(size.height) + 10)
            var origin = CGPoint(x: local.x + r + 8, y: local.y - box.height / 2)
            let bounds = root.bounds
            if origin.x + box.width > bounds.width - 8 { origin.x = local.x - r - 8 - box.width }
            origin.y = min(max(8, origin.y), bounds.height - box.height - 8)
            text.frame = CGRect(origin: origin, size: box)
            // CATextLayer has no padding, so inset with a sublayer.
            let holder = CALayer()
            holder.frame = text.frame
            holder.backgroundColor = purple.cgColor
            holder.cornerRadius = 7
            text.frame = CGRect(x: 8, y: 5, width: box.width - 16, height: box.height - 10)
            text.backgroundColor = NSColor.clear.cgColor
            holder.addSublayer(text)
            root.addSublayer(holder)
            marks.append(holder)
        }
    }

    func border(_ on: Bool) {
        borderOn = on
        for (w, _) in windows {
            guard let root = w.contentView?.layer else { continue }
            root.sublayers?.filter { $0.name == "border" }.forEach { $0.removeFromSuperlayer() }
            if on {
                let b = CALayer()
                b.name = "border"
                b.frame = root.bounds
                b.borderColor = purple.withAlphaComponent(0.85).cgColor
                b.borderWidth = 4
                b.cornerRadius = 10
                let glow = CABasicAnimation(keyPath: "opacity")
                glow.fromValue = 1.0
                glow.toValue = 0.45
                glow.duration = 1.2
                glow.autoreverses = true
                glow.repeatCount = .infinity
                b.add(glow, forKey: "glow")
                root.insertSublayer(b, at: 0)
                w.orderFrontRegardless()
            } else if marks.isEmpty {
                w.orderOut(nil)
            }
        }
    }
}

var overlay: Overlay! = nil

// MARK: - Live voice
//
// Hands-free listening with Apple's on-device speech recognition: the words
// appear in the bar as you speak and are sent after a short pause. Nothing
// leaves the Mac. If on-device recognition isn't available, Owlbright falls
// back to its own whisper recorder.

final class Voice {
    var engine = AVAudioEngine()
    var recognizer: SFSpeechRecognizer?
    var request: SFSpeechAudioBufferRecognitionRequest?
    var task: SFSpeechRecognitionTask?
    var on = false
    var text = ""
    var lastChange = Date()
    var segmentStart = Date()
    // Text from earlier recognition segments of the same utterance (the
    // recognizer can end a segment mid-sentence), and when the microphone
    // last heard speech-level sound. Ending only on a quiet transcript sent
    // tasks while the user was still talking: partial results stall for a
    // second at a time even while words keep coming.
    var committed = ""
    var lastSound = Date()
    var noiseFloor: Float = -60   // audio thread only
    var onset = Onset()           // audio thread only
    var timer: Timer?
    var generation = 0
    var starting = false
    // The audio of the current utterance, for a careful second pass with
    // whisper in Owlbright (only when it asks for it).
    let recorder = UtteranceRecorder()

    func unavailable(_ reason: String) {
        DispatchQueue.main.async {
            if !self.starting { return }
            self.starting = false
            emit("voice_unavailable", ["reason": reason])
        }
    }

    func start(locale: String, record: Bool = false) {
        if on || starting { return }
        starting = true
        recorder.enabled = record
        bar.setStatus(L("Starting the microphone…"))
        // If macOS never answers the permission requests, say so instead of
        // sitting silent, so Owlbright can switch to whisper.
        DispatchQueue.main.asyncAfter(deadline: .now() + 6) {
            if self.starting && !self.on {
                self.unavailable("macOS didn't answer the microphone or speech recognition request")
            }
        }
        let mic = AVCaptureDevice.authorizationStatus(for: .audio)
        let speech = SFSpeechRecognizer.authorizationStatus()
        if mic == .denied || mic == .restricted {
            unavailable("microphone permission is off. Turn on Owlbright Pilot in System Settings → Privacy & Security → Microphone")
            return
        }
        if speech == .denied || speech == .restricted {
            unavailable("speech recognition permission is off. Turn on Owlbright Pilot in System Settings → Privacy & Security → Speech Recognition")
            return
        }
        AVCaptureDevice.requestAccess(for: .audio) { micOK in
            guard micOK else {
                self.unavailable("microphone permission is off. Turn on Owlbright Pilot in System Settings → Privacy & Security → Microphone")
                return
            }
            SFSpeechRecognizer.requestAuthorization { status in
                DispatchQueue.main.async {
                    guard status == .authorized else {
                        self.unavailable("speech recognition permission is off. Turn on Owlbright Pilot in System Settings → Privacy & Security → Speech Recognition")
                        return
                    }
                    let loc = locale.isEmpty || locale == "auto" ? Locale.current : Locale(identifier: locale)
                    guard let r = SFSpeechRecognizer(locale: loc) ?? SFSpeechRecognizer(), r.supportsOnDeviceRecognition else {
                        self.unavailable("on-device speech recognition isn't available for this language")
                        return
                    }
                    self.recognizer = r
                    self.begin()
                }
            }
        }
    }

    func begin() {
        // A fresh engine each time: one made earlier keeps the old
        // microphone's format, and installTap throws (and the app crashes)
        // when the microphone changed meanwhile, AirPods for example.
        engine.inputNode.removeTap(onBus: 0)
        engine.stop()
        engine = AVAudioEngine()
        let input = engine.inputNode
        let format = input.outputFormat(forBus: 0)
        guard format.sampleRate > 0, format.channelCount > 0 else {
            unavailable("no microphone found")
            return
        }
        input.removeTap(onBus: 0)
        input.installTap(onBus: 0, bufferSize: 1024, format: format) { [weak self] buf, _ in
            guard let self = self else { return }
            self.request?.append(buf)
            self.recorder.append(buf)
            if self.isSpeech(buf) {
                DispatchQueue.main.async { self.lastSound = Date() }
            }
        }
        engine.prepare()
        do { try engine.start() } catch {
            unavailable("couldn't start the microphone: \(error.localizedDescription)")
            return
        }
        starting = false
        on = true
        committed = ""
        recorder.reset()
        lastSound = Date()
        bar.setStatus(bar.running ? L("Listening. Say something to change the plan, or \"stop\".") : L("Listening… just say what to do."))
        newSegment()
        timer = Timer.scheduledTimer(withTimeInterval: 0.15, repeats: true) { [weak self] _ in self?.tick() }
        bar.setListening(true)
        emit("listening", ["on": true])
    }

    func newSegment() {
        task?.cancel()
        request?.endAudio()
        generation += 1
        let gen = generation
        let req = SFSpeechAudioBufferRecognitionRequest()
        req.shouldReportPartialResults = true
        req.requiresOnDeviceRecognition = true
        req.taskHint = .dictation
        if #available(macOS 13.0, *) { req.addsPunctuation = true }
        request = req
        text = ""
        segmentStart = Date()
        lastChange = Date()
        task = recognizer?.recognitionTask(with: req) { [weak self] result, error in
            guard let self = self else { return }
            DispatchQueue.main.async {
                guard gen == self.generation else { return }
                if let result = result {
                    let t = result.bestTranscription.formattedString
                    if t != self.text {
                        self.text = t
                        self.lastChange = Date()
                        bar.setPartial(self.heard)
                        emit("partial", ["text": self.heard])
                    }
                    if result.isFinal { self.keepGoing() }
                } else if error != nil, self.on {
                    // The recognizer gives up after long silence; start again,
                    // keeping anything it had heard.
                    self.keepGoing()
                }
            }
        }
    }

    // isSpeech tells sound from the room's background noise: louder than a
    // slowly tracked noise floor by 12 dB. Runs on the audio thread.
    // The level is tracked in 10 ms windows (Onset): quieter levels are
    // followed quickly and louder ones slowly, so speech doesn't raise the
    // floor but a noisier room does over a few seconds.
    func isSpeech(_ buf: AVAudioPCMBuffer) -> Bool {
        guard let ch = buf.floatChannelData, buf.frameLength > 0 else { return false }
        return onset.feed(ch[0], count: Int(buf.frameLength), rate: buf.format.sampleRate)
    }

    var heard: String {
        [committed, text].filter { !$0.isEmpty }.joined(separator: " ").trimmingCharacters(in: .whitespacesAndNewlines)
    }

    // endPause is how long the user must be quiet before what they said is
    // sent: short for one-word answers (yes, stop), longer when the words so
    // far end mid-thought ("open Mail and").
    func endPause(_ t: String) -> TimeInterval { SpeechBoundary.pause(t) }

    func tick() {
        guard on else { return }
        let now = Date()
        let t = heard
        // Quiet means no new words AND no speech-level sound.
        let quiet = min(now.timeIntervalSince(lastChange), now.timeIntervalSince(lastSound))
        // A noisy room (music, a TV) can keep the sound up; 4 s with no new
        // words sends anyway.
        if !t.isEmpty && (quiet > endPause(t) || now.timeIntervalSince(lastChange) > SpeechBoundary.cap(t)) {
            finish()
        } else if t.isEmpty && now.timeIntervalSince(segmentStart) > 45 && now.timeIntervalSince(lastSound) > 5 {
            newSegment()
        }
        // Keep only the last moments of silence before someone speaks.
        if t.isEmpty && now.timeIntervalSince(lastSound) > 2 { recorder.keepLast(seconds: 1.5) }
    }

    func finish() {
        let t = heard
        committed = ""
        newSegment()
        bar.setPartial("")
        if t.isEmpty { recorder.reset(); return }
        var ev: [String: Any] = ["text": t]
        if let wav = recorder.write() { ev["wav"] = wav }
        emit("speech", ev)
    }

    // keepGoing starts a new recognition segment without sending: the
    // recognizer marked a segment final, but the user may still be talking.
    func keepGoing() {
        let t = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if !t.isEmpty { committed = [committed, t].filter { !$0.isEmpty }.joined(separator: " ") }
        newSegment()
        lastChange = Date()
        bar.setPartial(heard)
    }

    func stop() {
        guard on else { return }
        on = false
        committed = ""
        timer?.invalidate()
        timer = nil
        generation += 1
        task?.cancel()
        request?.endAudio()
        task = nil
        request = nil
        engine.inputNode.removeTap(onBus: 0)
        engine.stop()
        bar.setListening(false)
        emit("listening", ["on": false])
    }
}

var voice: Voice! = nil

// MARK: - Floating command bar

final class BarPanel: NSPanel {
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }
}

// Owlbright's colours, shared by the bar, the approval card and the ring.
enum Owl {
    static let purple = NSColor(calibratedRed: 0.498, green: 0.435, blue: 0.847, alpha: 1)      // #7f6fd8
    static let fill = NSColor(calibratedRed: 0.427, green: 0.365, blue: 0.800, alpha: 1)        // #6d5dcc
    static let soft = NSColor(calibratedRed: 0.725, green: 0.682, blue: 0.941, alpha: 1)        // #b9aef0
    static let ok = NSColor(calibratedRed: 0.561, green: 0.827, blue: 0.659, alpha: 1)          // #8fd3a8
    static let dark = NSAppearance(named: .darkAqua)
}

func owlBackground(radius: CGFloat) -> NSVisualEffectView {
    let bg = NSVisualEffectView()
    bg.material = .hudWindow
    bg.blendingMode = .behindWindow
    bg.state = .active
    bg.appearance = Owl.dark
    bg.wantsLayer = true
    bg.layer?.cornerRadius = radius
    bg.layer?.masksToBounds = true
    bg.layer?.borderWidth = 1
    bg.layer?.borderColor = NSColor.white.withAlphaComponent(0.10).cgColor
    return bg
}

func owlButton(_ title: String, primary: Bool = false, target: AnyObject, action: Selector) -> NSButton {
    let b = NSButton(title: L(title), target: target, action: action)
    b.bezelStyle = .rounded
    b.controlSize = .large
    if primary { b.bezelColor = Owl.fill }
    return b
}

// One finished or current step in the bar.
struct BarStep {
    var text: String
    var started: Date
    var took: TimeInterval? = nil
}

// The floating Pilot bar: sits at the bottom of the screen. Idle, it takes a
// task; while working it shows the recent steps, what Pilot is doing now, and
// a Stop button. Typing while it works adds an instruction.
final class Bar: NSObject, NSTextFieldDelegate {
    let panel: BarPanel
    let status = NSTextField(wrappingLabelWithString: "")
    let stepsBox = NSStackView()
    let field = NSTextField()
    let icon = NSImageView()
    let mic = NSButton(title: "", target: nil, action: nil)
    var go: NSButton! = nil
    var stop: NSButton! = nil
    var steps: [BarStep] = []
    var anchor: NSPoint? = nil   // bottom-left corner, kept when dragged
    var placing = false
    var running = false
    var listening = false
    var asking = false
    let card = AskCard()
    let width: CGFloat = 620

    override init() {
        panel = BarPanel(contentRect: NSRect(x: 0, y: 0, width: 620, height: 72),
                         styleMask: [.nonactivatingPanel, .borderless, .fullSizeContentView],
                         backing: .buffered, defer: false)
        super.init()
        panel.level = .floating
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
        panel.isMovableByWindowBackground = true
        panel.backgroundColor = .clear
        panel.isOpaque = false
        panel.hasShadow = true
        panel.hidesOnDeactivate = false
        panel.appearance = Owl.dark

        let bg = owlBackground(radius: 20)

        stepsBox.orientation = .vertical
        stepsBox.alignment = .leading
        stepsBox.spacing = 5
        stepsBox.isHidden = true

        status.font = .systemFont(ofSize: 13, weight: .medium)
        status.textColor = .labelColor
        status.maximumNumberOfLines = 3
        status.isHidden = true

        icon.image = NSImage(systemSymbolName: "cursorarrow.rays", accessibilityDescription: nil)
        icon.contentTintColor = Owl.soft
        icon.symbolConfiguration = .init(pointSize: 16, weight: .semibold)
        icon.setContentHuggingPriority(.required, for: .horizontal)

        field.isBordered = false
        field.drawsBackground = false
        field.focusRingType = .none
        field.font = .systemFont(ofSize: 15)
        field.textColor = .labelColor
        field.delegate = self
        field.target = self
        field.action = #selector(submit)
        field.setContentHuggingPriority(.defaultLow, for: .horizontal)
        field.cell?.usesSingleLineMode = true
        field.cell?.lineBreakMode = .byTruncatingTail

        mic.target = self
        mic.action = #selector(toggleMic)
        mic.isBordered = false
        mic.bezelStyle = .regularSquare
        mic.imagePosition = .imageOnly
        mic.symbolConfiguration = .init(pointSize: 15, weight: .medium)
        mic.toolTip = L("Listen (⌥Space). Hold ⌥⇧Space to talk.")
        mic.setContentHuggingPriority(.required, for: .horizontal)

        go = owlButton("Go", primary: true, target: self, action: #selector(submit))
        stop = owlButton("Stop  esc", target: self, action: #selector(stopPressed))
        stop.toolTip = L("Stop Pilot (Esc, or say “stop”)")

        let inputRow = NSStackView(views: [icon, field, mic, go, stop])
        inputRow.orientation = .horizontal
        inputRow.alignment = .centerY
        inputRow.spacing = 10

        let stack = NSStackView(views: [stepsBox, status, inputRow])
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = 10
        stack.edgeInsets = NSEdgeInsets(top: 14, left: 18, bottom: 14, right: 14)
        stack.translatesAutoresizingMaskIntoConstraints = false
        bg.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: bg.leadingAnchor),
            stack.trailingAnchor.constraint(equalTo: bg.trailingAnchor),
            stack.topAnchor.constraint(equalTo: bg.topAnchor),
            stack.bottomAnchor.constraint(equalTo: bg.bottomAnchor),
            inputRow.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -32),
            status.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -32),
            stepsBox.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -32),
            field.heightAnchor.constraint(greaterThanOrEqualToConstant: 28),
        ])
        panel.contentView = bg
        card.onAnswer = { [weak self] a in self?.answer(a) }
        // A drag by the user moves the anchor; our own resizes don't.
        NotificationCenter.default.addObserver(forName: NSWindow.didMoveNotification, object: panel, queue: .main) { [weak self] _ in
            guard let self = self, !self.placing, NSEvent.pressedMouseButtons & 1 == 1 else { return }
            self.anchor = self.panel.frame.origin
        }
        refresh()
    }

    // Bottom centre of the screen, above the Dock. It grows upwards and stays
    // where the user dragged it.
    func place() {
        guard let screen = NSScreen.main else { return }
        panel.layoutIfNeeded()
        let h = max(60, panel.contentView?.fittingSize.height ?? 60)
        // Auto Layout grows a window down from its top edge, which would push
        // the bar off the screen. Keep its bottom edge where it was put.
        if !panel.isVisible || anchor == nil {
            let vf = screen.visibleFrame
            anchor = NSPoint(x: vf.midX - width / 2, y: vf.minY + 28)
        }
        let a = anchor!
        placing = true
        panel.setFrame(NSRect(x: a.x, y: a.y, width: width, height: h), display: true)
        placing = false
        if asking { card.place(near: overlay.lastPoint, avoiding: panel.frame) }
    }

    func show(focus: Bool) {
        place()
        panel.orderFrontRegardless()
        if focus {
            panel.makeKey()
            panel.makeFirstResponder(field)
        }
    }

    func hide() {
        if running { return }
        card.hide()
        panel.orderOut(nil)
    }

    // ⌥Space: open the bar and listen, or close it when idle.
    func summon() {
        if panel.isVisible && !running && !asking {
            hide()
            emit("dismiss")
        } else {
            show(focus: true)
            emit("summon")
        }
    }

    func setStatus(_ s: String) {
        let s = L(s)
        status.stringValue = s
        status.isHidden = s.isEmpty
        if panel.isVisible { place() }
    }

    func setRunning(_ r: Bool) {
        if r && !running {
            steps = []
            renderSteps()
        }
        if !r, var last = steps.last, last.took == nil {
            last.took = Date().timeIntervalSince(last.started)
            steps[steps.count - 1] = last
            renderSteps()
        }
        running = r
        refresh()
        menuBar?.refresh()
    }

    // A new step started: the one before it is finished.
    func addStep(_ text: String) {
        let now = Date()
        if var last = steps.last, last.took == nil {
            last.took = now.timeIntervalSince(last.started)
            steps[steps.count - 1] = last
        }
        steps.append(BarStep(text: text, started: now))
        renderSteps()
    }

    func renderSteps() {
        stepsBox.arrangedSubviews.forEach { $0.removeFromSuperview() }
        // The current step is the status line; list up to four before it.
        let done = steps.filter { $0.took != nil }.suffix(4)
        for s in done {
            let mark = NSTextField(labelWithString: "✓")
            mark.font = .systemFont(ofSize: 11, weight: .bold)
            mark.textColor = Owl.ok
            let text = NSTextField(labelWithString: s.text)
            text.font = .systemFont(ofSize: 12.5)
            text.textColor = .secondaryLabelColor
            text.lineBreakMode = .byTruncatingTail
            text.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
            text.setContentHuggingPriority(.defaultLow, for: .horizontal)
            let took = NSTextField(labelWithString: String(format: "%.1fs", s.took ?? 0))
            took.font = .monospacedDigitSystemFont(ofSize: 11.5, weight: .regular)
            took.textColor = .tertiaryLabelColor
            took.setContentHuggingPriority(.required, for: .horizontal)
            let spacer = NSView()
            spacer.setContentHuggingPriority(.init(1), for: .horizontal)
            let row = NSStackView(views: [mark, text, spacer, took])
            row.orientation = .horizontal
            row.spacing = 8
            stepsBox.addArrangedSubview(row)
            row.widthAnchor.constraint(equalTo: stepsBox.widthAnchor).isActive = true
        }
        stepsBox.isHidden = done.isEmpty
        if panel.isVisible { place() }
    }

    func setListening(_ l: Bool) {
        listening = l
        refresh()
    }

    func setPartial(_ t: String) {
        field.stringValue = t
        if let editor = field.currentEditor() { editor.selectedRange = NSRange(location: (t as NSString).length, length: 0) }
    }

    func refresh() {
        stop.isHidden = !running
        go.isHidden = running
        go.keyEquivalent = running ? "" : "\r"
        mic.image = NSImage(systemSymbolName: listening ? "mic.fill" : "mic", accessibilityDescription: listening ? L("Stop listening") : L("Listen"))
        mic.contentTintColor = listening ? Owl.purple : .secondaryLabelColor
        let hint: String
        if running {
            hint = listening ? L("Listening… say something to change the plan") : L("Add an instruction, or say it")
        } else {
            hint = listening ? L("Listening… just say what to do") : L("What should I do? Hold ⌥⇧Space to talk")
        }
        field.placeholderAttributedString = NSAttributedString(string: hint, attributes: [
            .foregroundColor: NSColor.secondaryLabelColor, .font: NSFont.systemFont(ofSize: 15),
        ])
        if panel.isVisible { place() }
    }

    func ask(_ question: String, app: String, extra: [String: Any] = [:]) {
        asking = true
        show(focus: false)
        card.show(question, app: app, near: overlay.lastPoint, avoiding: panel.frame)
        askExtras(extra)
        overlay.pulse()
        NSSound(named: "Tink")?.play()
        menuBar?.refresh()
    }

    func endAsk() {
        asking = false
        askExtrasEnd()
        card.hide()
        overlay.stopPulse()
        place()
        menuBar?.refresh()
    }

    func answer(_ a: String) {
        endAsk()
        emit("answer", ["answer": a])
    }

    @objc func submit() {
        let text = field.stringValue.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        field.stringValue = ""
        emit("submit", ["text": text])
    }

    @objc func toggleMic() { emit("mic_toggle") }
    @objc func stopPressed() { emit("stop") }

    func control(_ control: NSControl, textView: NSTextView, doCommandBy sel: Selector) -> Bool {
        if voiceKey(sel) { return true }
        if sel == #selector(NSResponder.cancelOperation(_:)) {
            escape()
            return true
        }
        if sel == #selector(NSResponder.insertNewline(_:)) && asking && field.stringValue.isEmpty {
            answer("allow")
            return true
        }
        return false
    }

    func escape() {
        if asking { answer("stop"); return }
        if running || liveAudio?.liveOn == true { emit("stop"); return }
        hide()
        emit("dismiss")
    }
}

// The approval card. It sits beside the ring that marks the target, so it
// never covers what it asks about; with no ring it sits above the bar.
final class AskCard: NSObject {
    let panel: BarPanel
    let title = NSTextField(wrappingLabelWithString: "")
    let detail = NSTextField(wrappingLabelWithString: "")
    var inApp: NSButton! = nil
    var onAnswer: ((String) -> Void)?
    let width: CGFloat = 380

    override init() {
        panel = BarPanel(contentRect: NSRect(x: 0, y: 0, width: 340, height: 180),
                         styleMask: [.nonactivatingPanel, .borderless, .fullSizeContentView],
                         backing: .buffered, defer: false)
        super.init()
        panel.level = NSWindow.Level(rawValue: NSWindow.Level.statusBar.rawValue + 2)
        panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
        panel.backgroundColor = .clear
        panel.isOpaque = false
        panel.hasShadow = true
        panel.hidesOnDeactivate = false
        panel.appearance = Owl.dark

        let bg = owlBackground(radius: 16)
        title.font = .systemFont(ofSize: 15, weight: .semibold)
        title.textColor = .labelColor
        title.maximumNumberOfLines = 3
        detail.font = .systemFont(ofSize: 13)
        detail.textColor = .secondaryLabelColor
        detail.maximumNumberOfLines = 4

        let allow = owlButton("Allow", primary: true, target: self, action: #selector(allowOnce))
        allow.keyEquivalent = "\r"
        inApp = owlButton("Allow in this app", target: self, action: #selector(allowApp))
        inApp.toolTip = L("Don't ask again in this app until the task ends")
        let all = owlButton("Allow all", target: self, action: #selector(allowAll))
        all.toolTip = L("Don't ask again until the task ends")
        let skip = owlButton("Skip", target: self, action: #selector(skip))
        let stop = owlButton("Stop", target: self, action: #selector(stopTask))
        let row2 = NSStackView(views: [inApp, all])
        row2.orientation = .horizontal
        row2.distribution = .fillEqually
        row2.spacing = 8
        let row3 = NSStackView(views: [skip, stop])
        row3.orientation = .horizontal
        row3.distribution = .fillEqually
        row3.spacing = 8
        let hint = NSTextField(labelWithString: L("Return allows. Esc stops. Or say “yes” or “no”."))
        hint.font = .systemFont(ofSize: 11.5)
        hint.textColor = .tertiaryLabelColor

        let stack = NSStackView(views: [title, detail, allow, row2, row3, hint])
        stack.orientation = .vertical
        stack.alignment = .leading
        stack.spacing = 10
        stack.setCustomSpacing(4, after: title)
        stack.setCustomSpacing(14, after: detail)
        stack.edgeInsets = NSEdgeInsets(top: 18, left: 18, bottom: 16, right: 18)
        stack.translatesAutoresizingMaskIntoConstraints = false
        bg.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: bg.leadingAnchor),
            stack.trailingAnchor.constraint(equalTo: bg.trailingAnchor),
            stack.topAnchor.constraint(equalTo: bg.topAnchor),
            stack.bottomAnchor.constraint(equalTo: bg.bottomAnchor),
            title.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -36),
            detail.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -36),
            allow.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -36),
            row2.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -36),
            row3.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -36),
        ])
        panel.contentView = bg
    }

    // "Allow: click “Send”?" reads better as a title and a line.
    func show(_ question: String, app: String, near point: CGPoint?, avoiding bar: NSRect) {
        inApp.title = app.isEmpty ? L("Allow in this app") : L("Allow in {app}").replacingOccurrences(of: "{app}", with: app)
        inApp.isHidden = app.isEmpty
        inApp.lineBreakMode = .byTruncatingTail
        var q = question.trimmingCharacters(in: .whitespacesAndNewlines)
        if q.hasPrefix("Allow: ") {
            q.removeFirst("Allow: ".count)
            if q.hasSuffix("?") { q.removeLast() }
            title.stringValue = L("Allow this step?")
            detail.stringValue = q.prefix(1).uppercased() + q.dropFirst()
            detail.isHidden = false
        } else {
            title.stringValue = q
            detail.isHidden = true
        }
        place(near: point, avoiding: bar)
        panel.orderFrontRegardless()
        panel.makeKey()
    }

    func place(near point: CGPoint?, avoiding bar: NSRect) {
        panel.layoutIfNeeded()
        let h = max(150, panel.contentView?.fittingSize.height ?? 180)
        let screen = NSScreen.screens.first { s in point.map { s.frame.contains($0) } ?? false } ?? NSScreen.main
        guard let vf = screen?.visibleFrame else { return }
        var f = NSRect(x: bar.midX - width / 2, y: bar.maxY + 12, width: width, height: h)
        if let p = point {
            // Beside the ring: right if it fits, else left; centred on it.
            let gap: CGFloat = 44
            f.origin.x = p.x + gap + width <= vf.maxX - 12 ? p.x + gap : p.x - gap - width
            f.origin.y = p.y - h / 2
        }
        f.origin.x = min(max(vf.minX + 12, f.origin.x), vf.maxX - width - 12)
        f.origin.y = min(max(vf.minY + 12, f.origin.y), vf.maxY - h - 12)
        // Don't sit on the bar.
        if f.intersects(bar) { f.origin.y = bar.maxY + 12 }
        panel.setFrame(f, display: true)
    }

    func hide() { panel.orderOut(nil) }

    @objc func allowOnce() { onAnswer?("allow") }
    @objc func allowAll() { onAnswer?("allow_all") }
    @objc func allowApp() { onAnswer?("allow_app") }
    @objc func skip() { onAnswer?("skip") }
    @objc func stopTask() { onAnswer?("stop") }
}

var bar: Bar! = nil

// MARK: - Hot keys (⌥Space opens the bar and listens; hold ⌥⇧Space to talk)

var hotKeyRefs: [EventHotKeyRef?] = []

func installHotKeys() {
    var types = [
        EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed)),
        EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyReleased)),
    ]
    InstallEventHandler(GetApplicationEventTarget(), { _, event, _ -> OSStatus in
        guard let event = event else { return noErr }
        var hk = EventHotKeyID()
        GetEventParameter(event, EventParamName(kEventParamDirectObject), EventParamType(typeEventHotKeyID),
                          nil, MemoryLayout<EventHotKeyID>.size, nil, &hk)
        let pressed = GetEventKind(event) == UInt32(kEventHotKeyPressed)
        DispatchQueue.main.async {
            switch (hk.id, pressed) {
            case (1, true): bar.summon()
            case (2, true): bar.show(focus: false); emit("talk_down")
            case (2, false): emit("talk_up")
            default: break
            }
        }
        return noErr
    }, types.count, &types, nil, nil)
    let sig = OSType(0x4F57_4C42) // "OWLB"
    var ref1: EventHotKeyRef?
    RegisterEventHotKey(UInt32(kVK_Space), UInt32(optionKey), EventHotKeyID(signature: sig, id: 1),
                        GetApplicationEventTarget(), 0, &ref1)
    var ref2: EventHotKeyRef?
    RegisterEventHotKey(UInt32(kVK_Space), UInt32(optionKey | shiftKey), EventHotKeyID(signature: sig, id: 2),
                        GetApplicationEventTarget(), 0, &ref2)
    hotKeyRefs = [ref1, ref2]
}

// Esc anywhere stops a running task. Clicks and typing by the user (not by
// Pilot, whose events are tagged) are reported so Pilot can step aside.
var lastActive = Date.distantPast

func installMonitors() {
    // Esc inside Pilot's own windows (the approval card has focus) too.
    NSEvent.addLocalMonitorForEvents(matching: [.keyDown]) { e in
        if voiceKeyDown(e.keyCode) { return nil }
        if e.keyCode == UInt16(kVK_Escape) && (bar.asking || bar.running) {
            bar.escape()
            return nil
        }
        return e
    }
    NSEvent.addGlobalMonitorForEvents(matching: [.keyDown, .leftMouseDown, .rightMouseDown, .scrollWheel]) { e in
        if let cg = e.cgEvent, cg.getIntegerValueField(.eventSourceUserData) == ownEventTag { return }
        if e.type == .keyDown && e.keyCode == UInt16(kVK_Escape) {
            if bar.running || bar.asking { bar.escape() }
            return
        }
        guard bar.running else { return }
        if Date().timeIntervalSince(lastActive) > 0.4 {
            lastActive = Date()
            emit("user_active")
        }
    }
}

// MARK: - Commands

let work = DispatchQueue(label: "owlbright.pilot.work")

func handle(_ req: [String: Any]) {
    let id = req["id"]
    let cmd = (req["cmd"] as? String) ?? ""
    let args = (req["args"] as? [String: Any]) ?? [:]
    func num(_ k: String) -> Double? { (args[k] as? NSNumber)?.doubleValue }

    if handleEyes(id, cmd, args) { return }
    if handleSteady(id, cmd, args) { return }
    switch cmd {
    // UI commands run on the main thread.
    case "ui.show", "ui.hide", "ui.status", "ui.step", "ui.running", "ui.ask", "ui.endAsk", "ui.listening", "ui.partial",
         "ui.mark", "ui.clearMark", "ui.border", "voice.start", "voice.stop":
        DispatchQueue.main.async {
            switch cmd {
            case "ui.show": bar.show(focus: (args["focus"] as? Bool) ?? true)
            case "ui.hide": bar.hide()
            case "ui.status": bar.setStatus((args["text"] as? String) ?? "")
            case "ui.step": bar.addStep((args["text"] as? String) ?? "")
            case "ui.running": bar.setRunning((args["on"] as? Bool) ?? false)
            case "ui.ask": bar.ask((args["text"] as? String) ?? "Allow this step?", app: (args["app"] as? String) ?? "", extra: args)
            case "ui.endAsk": bar.endAsk()
            case "ui.listening": bar.setListening((args["on"] as? Bool) ?? false)
            case "ui.partial": bar.setPartial((args["text"] as? String) ?? "")
            case "ui.mark":
                overlay.mark(at: CGPoint(x: num("x") ?? 0, y: num("y") ?? 0),
                             label: (args["label"] as? String) ?? "", kind: (args["kind"] as? String) ?? "click")
            case "ui.clearMark": overlay.clear()
            case "ui.border": overlay.border((args["on"] as? Bool) ?? false)
            case "voice.start": voice.start(locale: (args["locale"] as? String) ?? "", record: (args["record"] as? Bool) ?? false)
            case "voice.stop": voice.stop()
            default: break
            }
            reply(id, [:])
        }
        return
    case "live.audio.start", "live.audio.stop", "ui.live":
        handleLive(id, cmd, args)
        return
    case "screenshot":
        screenshot(args) { r in
            switch r {
            case .success(let v): reply(id, v)
            case .failure(let e): fail(id, e.message)
            }
        }
        return
    default:
        break
    }

    work.async {
        do {
            switch cmd {
            case "ping":
                reply(id, ["version": 1, "accessibility": AXIsProcessTrusted(), "screen": CGPreflightScreenCaptureAccess()])
            case "permissions":
                let opts = [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true] as CFDictionary
                let ax = AXIsProcessTrustedWithOptions(opts)
                var screen = CGPreflightScreenCaptureAccess()
                if !screen { screen = CGRequestScreenCaptureAccess() }
                reply(id, ["accessibility": ax, "screen": screen])
            case "tree":
                guard AXIsProcessTrusted() else { throw PilotError("Owlbright Pilot doesn't have Accessibility permission. Turn it on in System Settings → Privacy & Security → Accessibility") }
                reply(id, try tree(args))
            case "press":
                reply(id, try press(Int(num("id") ?? -1)))
            case "setText":
                reply(id, try setText(Int(num("id") ?? -1), (args["text"] as? String) ?? ""))
            case "focus":
                let el = try element(Int(num("id") ?? -1))
                AXUIElementSetAttributeValue(el, kAXFocusedAttribute as CFString, kCFBooleanTrue)
                reply(id, [:])
            case "click":
                guard let x = num("x"), let y = num("y") else { throw PilotError("click needs x and y") }
                click(at: CGPoint(x: x, y: y), button: (args["button"] as? String) ?? "left", count: Int(num("count") ?? 1))
                reply(id, [:])
            case "recheck":
                // The element as it is now, to catch a target that changed or
                // went away between reading the screen and acting on it.
                let n = Int(num("id") ?? -1)
                guard n >= 0, n < lastElements.count else { reply(id, ["gone": true]); break }
                let el = lastElements[n]
                var roleRef: CFTypeRef?
                if AXUIElementCopyAttributeValue(el, kAXRoleAttribute as CFString, &roleRef) != .success {
                    reply(id, ["gone": true]); break
                }
                var d = describe(el)
                d.removeValue(forKey: "value")
                if let f = frameOf(el) { d["frame"] = [Int(f.origin.x), Int(f.origin.y), Int(f.width), Int(f.height)] }
                reply(id, d)
            case "elementAt":
                guard let x = num("x"), let y = num("y") else { throw PilotError("elementAt needs x and y") }
                var el: AXUIElement?
                if AXUIElementCopyElementAtPosition(systemWide, Float(x), Float(y), &el) == .success, let el = el {
                    reply(id, describe(el))
                } else {
                    reply(id, [:])
                }
            case "type":
                giveFocusBack()
                try terminalGuard(args)
                try typeText((args["text"] as? String) ?? "", realKeys: (args["realKeys"] as? Bool) ?? false)
                reply(id, [:])
            case "key":
                giveFocusBack()
                try terminalGuard(args)
                try pressKeys((args["keys"] as? String) ?? "")
                reply(id, [:])
            case "scroll":
                var at: CGPoint? = nil
                if let x = num("x"), let y = num("y") { at = CGPoint(x: x, y: y) }
                scroll(dx: Int(num("dx") ?? 0), dy: Int(num("dy") ?? 0), at: at)
                reply(id, [:])
            case "drag":
                guard let x1 = num("x1"), let y1 = num("y1"), let x2 = num("x2"), let y2 = num("y2") else { throw PilotError("drag needs x1, y1, x2, y2") }
                drag(from: CGPoint(x: x1, y: y1), to: CGPoint(x: x2, y: y2))
                reply(id, [:])
            case "hover":
                guard let x = num("x"), let y = num("y") else { throw PilotError("hover needs x and y") }
                glide(to: CGPoint(x: x, y: y))
                reply(id, [:])
            case "paste":
                giveFocusBack()
                try terminalGuard(args)
                if focusedIsSecure() { throw PilotError("the focused field is a password field. Owlbright never types passwords; ask the user to type it") }
                let text = (args["text"] as? String) ?? ""
                guard !text.isEmpty else { throw PilotError("nothing to paste") }
                // Paste through the clipboard, then put back what was there.
                var saved: [[NSPasteboard.PasteboardType: Data]] = []
                DispatchQueue.main.sync {
                    let pb = NSPasteboard.general
                    for item in pb.pasteboardItems ?? [] {
                        var d: [NSPasteboard.PasteboardType: Data] = [:]
                        for t in item.types { if let v = item.data(forType: t) { d[t] = v } }
                        saved.append(d)
                    }
                    pb.clearContents()
                    pb.setString(text, forType: .string)
                }
                usleep(50_000)
                try pressKeys("cmd+v")
                usleep(600_000)
                DispatchQueue.main.sync {
                    let pb = NSPasteboard.general
                    pb.clearContents()
                    let items = saved.map { d -> NSPasteboardItem in
                        let it = NSPasteboardItem()
                        for (t, v) in d { it.setData(v, forType: t) }
                        return it
                    }
                    if !items.isEmpty { pb.writeObjects(items) }
                }
                reply(id, [:])
            case "activate":
                // Bring a running app to the front. macOS can ignore activation
                // requests from background processes (like `open -a` sent by
                // Owlbright), so fall back to setting AXFrontmost.
                let want = ((args["name"] as? String) ?? "").lowercased()
                let bid = (args["bundleId"] as? String) ?? ""
                let apps = NSWorkspace.shared.runningApplications.filter { a in
                    a.activationPolicy == .regular && ((!bid.isEmpty && a.bundleIdentifier == bid) ||
                        (!want.isEmpty && ((a.localizedName ?? "").lowercased() == want ||
                            (a.bundleURL?.deletingPathExtension().lastPathComponent ?? "").lowercased() == want)))
                }
                guard let target = apps.first else { throw PilotError("that app isn't running") }
                var ok = false
                DispatchQueue.main.sync {
                    target.unhide()
                    _ = target.activate(options: [.activateAllWindows])
                }
                for _ in 0..<8 {
                    usleep(100_000)
                    if frontmostApp()?.processIdentifier == target.processIdentifier { ok = true; break }
                }
                if !ok && AXIsProcessTrusted() {
                    let el = AXUIElementCreateApplication(target.processIdentifier)
                    AXUIElementSetAttributeValue(el, kAXFrontmostAttribute as CFString, kCFBooleanTrue)
                    for _ in 0..<8 {
                        usleep(100_000)
                        if frontmostApp()?.processIdentifier == target.processIdentifier { ok = true; break }
                    }
                }
                let now = frontmostApp()
                reply(id, ["ok": ok, "app": target.localizedName ?? "", "front": now?.localizedName ?? ""])
            case "frontmost":
                let app = frontmostApp()
                reply(id, ["app": app?.localizedName ?? "", "bundleId": app?.bundleIdentifier ?? "", "pid": Int(app?.processIdentifier ?? 0),
                           "file": app?.bundleURL?.deletingPathExtension().lastPathComponent ?? ""])
            case "menuPick":
                reply(id, try menuPick((args["path"] as? [String]) ?? []))
            case "mailDraft", "newNote", "appendNote", "addReminder", "readPage", "addEvent", "fillCells", "formatCells", "filledCells":
                let src = try scriptFor(cmd, args)
                var out = ""
                var failure: Error? = nil
                DispatchQueue.main.sync {
                    do { out = try runScript(src) } catch { failure = error }
                }
                if let f = failure { throw f }
                reply(id, ["result": out])
            case "focused":
                if let f = attr(systemWide, kAXFocusedUIElementAttribute) {
                    reply(id, describe(f as! AXUIElement))
                } else {
                    reply(id, [:])
                }
            case "quit":
                reply(id, [:])
                exit(0)
            default:
                guard try handleMore(cmd, args, id) else { throw PilotError("unknown command \(cmd)") }
            }
        } catch let e as PilotError {
            fail(id, e.message)
        } catch {
            fail(id, error.localizedDescription)
        }
    }
}

// MARK: - More commands: pointer, held keys, drawing, window layout, mode

// handleMore runs the commands added for instant commands, held keys,
// drawing, arranging windows and Pilot's mode switch. It returns false for
// unknown commands. Runs on the work queue.
func handleMore(_ cmd: String, _ args: [String: Any], _ id: Any?) throws -> Bool {
    func num(_ k: String) -> Double? { (args[k] as? NSNumber)?.doubleValue }
    switch cmd {
    case "pointer":
        let p = CGEvent(source: nil)?.location ?? .zero
        reply(id, ["x": p.x, "y": p.y])
    case "keyHold":
        giveFocusBack()
        try terminalGuard(args)
        let ms = max(50, min(Int(num("ms") ?? 500), 5000))
        try holdKeys((args["keys"] as? String) ?? "", ms: ms)
        reply(id, [:])
    case "draw":
        guard let raw = args["points"] as? [[Any]], raw.count >= 2 else { throw PilotError("draw needs at least two points") }
        let pts = raw.compactMap { p -> CGPoint? in
            guard p.count == 2, let x = (p[0] as? NSNumber)?.doubleValue, let y = (p[1] as? NSNumber)?.doubleValue else { return nil }
            return CGPoint(x: x, y: y)
        }
        guard pts.count >= 2 else { throw PilotError("draw needs points as [x, y]") }
        drawPath(pts)
        reply(id, [:])
    case "arrange":
        reply(id, try arrangeWindow(args))
    case "ui.mode":
        let mode = (args["mode"] as? String) ?? ""
        let name = (args["name"] as? String) ?? "Drive"
        DispatchQueue.main.async {
            modeSwitch.set(mode: mode, name: name)
            reply(id, [:])
        }
    default:
        return false
    }
    return true
}

// holdKeys presses a key combination, holds it, then lets go.
func holdKeys(_ combo: String, ms: Int) throws {
    let parts = combo.lowercased().split(separator: "+").map { $0.trimmingCharacters(in: .whitespaces) }
    var flags = CGEventFlags()
    var key: String? = nil
    for p in parts {
        switch p {
        case "cmd", "command": flags.insert(.maskCommand)
        case "shift": flags.insert(.maskShift)
        case "alt", "option", "opt": flags.insert(.maskAlternate)
        case "ctrl", "control": flags.insert(.maskControl)
        default: key = p
        }
    }
    guard let k = key else { throw PilotError("unknown key \"\(combo)\"") }
    var code: Int
    if k.count == 1, let ch = k.first, let (c, _) = layoutKeys()[ch] {
        code = Int(c)
    } else if let c = keyCodes[k] {
        code = c
    } else {
        throw PilotError("unknown key \"\(combo)\"")
    }
    let src = CGEventSource(stateID: .hidSystemState)
    let down = CGEvent(keyboardEventSource: src, virtualKey: CGKeyCode(code), keyDown: true)
    down?.flags = flags
    post(down)
    // Held keys repeat, like a real keyboard, so games see a held key.
    let end = Date().addingTimeInterval(Double(ms) / 1000)
    usleep(300_000)
    while Date() < end {
        let rep = CGEvent(keyboardEventSource: src, virtualKey: CGKeyCode(code), keyDown: true)
        rep?.flags = flags
        rep?.setIntegerValueField(.keyboardEventAutorepeat, value: 1)
        post(rep)
        usleep(50_000)
    }
    let up = CGEvent(keyboardEventSource: src, virtualKey: CGKeyCode(code), keyDown: false)
    up?.flags = flags
    post(up)
}

// drawPath presses at the first point, drags through the rest and lets go.
func drawPath(_ pts: [CGPoint]) {
    glide(to: pts[0])
    usleep(60_000)
    post(CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown, mouseCursorPosition: pts[0], mouseButton: .left))
    usleep(80_000)
    for p in pts.dropFirst() {
        let a = CGEvent(source: nil)?.location ?? p
        let dist = hypot(p.x - a.x, p.y - a.y)
        glide(to: p, type: .leftMouseDragged, steps: max(2, min(Int(dist / 6), 30)), pause: 8_000)
    }
    usleep(60_000)
    post(CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: pts[pts.count - 1], mouseButton: .left))
}

// arrangeWindow moves an app's main window to fractions of the screen it is on.
func arrangeWindow(_ args: [String: Any]) throws -> [String: Any] {
    guard AXIsProcessTrusted() else { throw PilotError("Owlbright Pilot doesn't have Accessibility permission") }
    func num(_ k: String) -> CGFloat { CGFloat((args[k] as? NSNumber)?.doubleValue ?? 0) }
    let want = ((args["name"] as? String) ?? "").lowercased()
    let bid = (args["bundleId"] as? String) ?? ""
    let app = NSWorkspace.shared.runningApplications.first { a in
        a.activationPolicy == .regular && ((!bid.isEmpty && a.bundleIdentifier == bid) ||
            (!want.isEmpty && ((a.localizedName ?? "").lowercased() == want ||
                (a.bundleURL?.deletingPathExtension().lastPathComponent ?? "").lowercased() == want)))
    } ?? (want.isEmpty && bid.isEmpty ? frontmostApp() : nil)
    guard let target = app else { throw PilotError("that app isn't running") }
    let ax = AXUIElementCreateApplication(target.processIdentifier)
    var win: AXUIElement? = nil
    if let w = attr(ax, kAXMainWindowAttribute) { win = (w as! AXUIElement) }
    if win == nil, let w = attr(ax, kAXFocusedWindowAttribute) { win = (w as! AXUIElement) }
    if win == nil, let ws = attr(ax, kAXWindowsAttribute) as? [AXUIElement] { win = ws.first }
    guard let w = win else { throw PilotError("\(target.localizedName ?? "that app") has no window to move") }
    // The screen the window is on, in Accessibility's top-left coordinates.
    let mainH = NSScreen.screens.first?.frame.height ?? 0
    let cur = frameOf(w) ?? .zero
    let mid = CGPoint(x: cur.midX, y: mainH - cur.midY)
    var screen: NSScreen? = nil
    DispatchQueue.main.sync { screen = NSScreen.screens.first { $0.frame.contains(mid) } ?? NSScreen.main }
    guard let sc = screen else { throw PilotError("no screen") }
    let vf = sc.visibleFrame
    let top = mainH - vf.maxY
    var pos = CGPoint(x: vf.minX + num("x") * vf.width, y: top + num("y") * vf.height)
    var size = CGSize(width: max(200, num("w") * vf.width), height: max(150, num("h") * vf.height))
    // Size first, then position, then size again: some apps clamp one by the other.
    if let v = AXValueCreate(.cgSize, &size) { AXUIElementSetAttributeValue(w, kAXSizeAttribute as CFString, v) }
    if let v = AXValueCreate(.cgPoint, &pos) { AXUIElementSetAttributeValue(w, kAXPositionAttribute as CFString, v) }
    if let v = AXValueCreate(.cgSize, &size) { AXUIElementSetAttributeValue(w, kAXSizeAttribute as CFString, v) }
    let now = frameOf(w) ?? .zero
    return ["app": target.localizedName ?? "", "frame": [Int(now.minX), Int(now.minY), Int(now.width), Int(now.height)]]
}

// ModeSwitch is a small button in Pilot's bar showing the mode; clicking it
// cycles Drive, Background, Dry run and Guide.
final class ModeSwitch: NSObject {
    let button = NSButton(title: "Drive", target: nil, action: nil)
    var mode = ""
    let order = ["", "background", "dryrun", "guide"]
    let names = ["": "Drive", "background": "Background", "dryrun": "Dry run", "guide": "Guide"]
    var installed = false

    override init() {
        super.init()
        button.target = self
        button.action = #selector(next)
        button.bezelStyle = .inline
        button.controlSize = .small
        button.font = .systemFont(ofSize: 11, weight: .semibold)
        button.toolTip = L("Pilot's mode. Click to switch: Drive uses the mouse and keyboard, Background never moves the pointer, Dry run only shows what it would do, Guide only points.")
        button.setContentHuggingPriority(.required, for: .horizontal)
    }

    func install() {
        guard !installed, let b = bar, let row = b.go.superview as? NSStackView else { return }
        installed = true
        let at = row.arrangedSubviews.firstIndex(of: b.mic) ?? max(0, row.arrangedSubviews.count - 2)
        row.insertArrangedSubview(button, at: at)
    }

    func set(mode: String, name: String) {
        install()
        self.mode = mode
        button.title = L(name.isEmpty ? (names[mode] ?? "Drive") : name)
        button.contentTintColor = mode.isEmpty ? .secondaryLabelColor : Owl.soft
    }

    @objc func next() {
        let i = order.firstIndex(of: mode) ?? 0
        let m = order[(i + 1) % order.count]
        set(mode: m, name: names[m] ?? "Drive")
        emit("mode", ["mode": m])
    }
}

var modeSwitch = ModeSwitch()

// MARK: - Menus and scriptable apps

func menuTitle(_ s: String) -> String {
    s.lowercased().replacingOccurrences(of: "…", with: "").replacingOccurrences(of: "...", with: "")
        .trimmingCharacters(in: .whitespacesAndNewlines)
}

// menuPick chooses a menu command in the app in front, like
// ["File", "Export as PDF"], without opening the menus on screen.
func menuPick(_ path: [String]) throws -> [String: Any] {
    let want = path.map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
    guard !want.isEmpty else { throw PilotError("say which menu command, like File > Export") }
    guard let app = frontmostApp() else { throw PilotError("no app is in front") }
    let axApp = AXUIElementCreateApplication(app.processIdentifier)
    guard let barRef = attr(axApp, kAXMenuBarAttribute) else { throw PilotError("\(app.localizedName ?? "This app") has no menu bar") }
    var current = barRef as! AXUIElement
    var trail: [String] = []
    for (i, name) in want.enumerated() {
        var kids = (attr(current, kAXChildrenAttribute) as? [AXUIElement]) ?? []
        // A menu bar item or a submenu item holds its menu as its only child.
        if kids.count == 1, attrString(kids[0], kAXRoleAttribute) == kAXMenuRole as String {
            kids = (attr(kids[0], kAXChildrenAttribute) as? [AXUIElement]) ?? []
        }
        let titled = kids.map { ($0, attrString($0, kAXTitleAttribute)) }.filter { !$0.1.isEmpty }
        let n = menuTitle(name)
        guard let hit = titled.first(where: { menuTitle($0.1) == n }) ?? titled.first(where: { menuTitle($0.1).hasPrefix(n) }) else {
            let where_ = trail.isEmpty ? "the menu bar" : trail.joined(separator: " > ")
            let names = titled.map { $0.1 }.prefix(40).joined(separator: ", ")
            throw PilotError("there's no \"\(name)\" in \(where_). It has: \(names)")
        }
        trail.append(hit.1)
        if i == want.count - 1 {
            if let on = attr(hit.0, kAXEnabledAttribute) as? Bool, !on {
                throw PilotError("\(trail.joined(separator: " > ")) is greyed out right now")
            }
            guard AXUIElementPerformAction(hit.0, kAXPressAction as CFString) == .success else {
                throw PilotError("couldn't choose \(trail.joined(separator: " > "))")
            }
            return ["picked": trail.joined(separator: " > ")]
        }
        current = hit.0
    }
    return [:]
}

// AppleScript string literal contents.
func asText(_ s: String) -> String {
    s.replacingOccurrences(of: "\\", with: "\\\\").replacingOccurrences(of: "\"", with: "\\\"")
}

// cellRef splits "B3" into column 2 and row 3.
func cellRef(_ s: String) -> (Int, Int)? {
    let up = s.uppercased().trimmingCharacters(in: .whitespaces)
    var col = 0, digits = ""
    for ch in up {
        if let a = ch.asciiValue, a >= 65, a <= 90, digits.isEmpty { col = col * 26 + Int(a - 64) }
        else if ch.isNumber { digits.append(ch) }
        else { return nil }
    }
    guard col > 0, let row = Int(digits), row > 0 else { return nil }
    return (col, row)
}

func colName(_ c: Int) -> String {
    var c = c, s = ""
    while c > 0 { let r = (c - 1) % 26; s = String(UnicodeScalar(65 + r)!) + s; c = (c - 1) / 26 }
    return s
}

// fillCellsScript writes a block of values and formulas starting at a cell,
// in Excel or Numbers, whichever is in front.
func fillCellsScript(_ start: String, _ rows: [[String]]) throws -> String {
    guard let (c0, r0) = cellRef(start.isEmpty ? "A1" : start) else { throw PilotError("start should be a cell like A1") }
    let width = rows.map { $0.count }.max() ?? 0
    guard !rows.isEmpty, width > 0 else { throw PilotError("give at least one row of cells") }
    guard rows.count * width <= 2000 else { throw PilotError("that's too many cells for one step; split it up") }
    let grid = rows.map { $0 + Array(repeating: "", count: width - $0.count) }
    let end = colName(c0 + width - 1) + String(r0 + rows.count - 1)
    let range = colName(c0) + String(r0) + ":" + end
    switch frontmostApp()?.bundleIdentifier ?? "" {
    case "com.microsoft.Excel":
        // Setting formula takes plain values too, and Excel reads numbers and dates as it would when typed.
        let list = "{" + grid.map { "{" + $0.map { "\"" + asText($0) + "\"" }.joined(separator: ", ") + "}" }.joined(separator: ", ") + "}"
        return "tell application \"Microsoft Excel\"\nif (count of workbooks) = 0 then make new workbook\nset formula of range \"\(range)\" of active sheet to \(list)\nend tell\nreturn \"Filled \(range)\""
    case "com.apple.iWork.Numbers":
        var lines = ["tell application \"Numbers\"", "tell table 1 of active sheet of front document"]
        for (i, row) in grid.enumerated() {
            for (j, v) in row.enumerated() where !v.isEmpty {
                let cell = colName(c0 + j) + String(r0 + i)
                let leadingZero = v.count > 1 && v.hasPrefix("0") && !v.hasPrefix("0.")
                let lit = Double(v) != nil && !leadingZero ? v : "\"" + asText(v) + "\""
                lines.append("set value of cell \"\(cell)\" to \(lit)")
            }
        }
        lines += ["end tell", "end tell", "return \"Filled \(range)\""]
        return lines.joined(separator: "\n")
    default:
        throw PilotError("fill_cells works in Microsoft Excel and Numbers; bring one of them to the front first")
    }
}

// filledCellsScript counts the cells that already hold something in the
// range fill_cells would write, and names the document, as "N|name", so
// Pilot never overwrites someone's data without asking.
func filledCellsScript(_ start: String, _ rows: [[String]]) throws -> String {
    guard let (c0, r0) = cellRef(start.isEmpty ? "A1" : start) else { throw PilotError("start should be a cell like A1") }
    let width = max(rows.map { $0.count }.max() ?? 1, 1)
    let range = colName(c0) + String(r0) + ":" + colName(c0 + width - 1) + String(r0 + max(rows.count, 1) - 1)
    switch frontmostApp()?.bundleIdentifier ?? "" {
    case "com.microsoft.Excel":
        return """
        tell application "Microsoft Excel"
        if (count of workbooks) = 0 then return "0|"
        set v to value of range "\(range)" of active sheet
        if class of v is not list then set v to {{v}}
        set n to 0
        repeat with r in v
        set r to contents of r
        if class of r is not list then set r to {r}
        repeat with x in r
        set x to contents of x
        if x is not missing value and x is not "" then set n to n + 1
        end repeat
        end repeat
        return (n as text) & "|" & (name of active workbook)
        end tell
        """
    case "com.apple.iWork.Numbers":
        return """
        tell application "Numbers"
        if (count of documents) = 0 then return "0|"
        set n to 0
        tell table 1 of active sheet of front document
        repeat with c in cells of range "\(range)"
        if value of c is not missing value then set n to n + 1
        end repeat
        end tell
        return (n as text) & "|" & (name of front document)
        end tell
        """
    default:
        throw PilotError("fill_cells works in Microsoft Excel and Numbers")
    }
}

// formatCellsScript styles ranges in Excel or Numbers. Go has already checked
// the ranges and turned colors into [r, g, b].
func formatCellsScript(_ styles: [[String: Any]]) throws -> String {
    guard !styles.isEmpty else { throw PilotError("give at least one style") }
    func rgb(_ v: Any?, scale: Int) -> String? {
        guard let a = v as? [Any], a.count == 3 else { return nil }
        let n = a.map { (($0 as? NSNumber)?.intValue ?? 0) * scale }
        return "{\(n[0]), \(n[1]), \(n[2])}"
    }
    let bundle = frontmostApp()?.bundleIdentifier ?? ""
    var lines: [String] = []
    var notes: [String] = []
    switch bundle {
    case "com.microsoft.Excel":
        lines.append("tell application \"Microsoft Excel\"")
        for s in styles {
            guard let range = s["range"] as? String else { continue }
            lines.append("set r to range \"\(asText(range))\" of active sheet")
            if let b = s["bold"] as? Bool { lines.append("set bold of font object of r to \(b)") }
            if let b = s["italic"] as? Bool { lines.append("set italic of font object of r to \(b)") }
            if let f = s["font"] as? String { lines.append("set name of font object of r to \"\(asText(f))\"") }
            if let z = s["size"] as? NSNumber { lines.append("set font size of font object of r to \(z.doubleValue)") }
            if let c = rgb(s["color"], scale: 1) { lines.append("set color of font object of r to \(c)") }
            if let c = rgb(s["fill"], scale: 1) { lines.append("set color of interior object of r to \(c)") }
            if let f = s["numberFormat"] as? String { lines.append("set number format of r to \"\(asText(f))\"") }
            if let a = s["align"] as? String, ["left", "center", "right"].contains(a) {
                lines.append("set horizontal alignment of r to horizontal align \(a)")
            }
            if let w = s["wrap"] as? Bool { lines.append("set wrap text of r to \(w)") }
            if (s["autofit"] as? Bool) == true { lines.append("autofit (entire column of r)") }
        }
        lines.append("end tell")
    case "com.apple.iWork.Numbers":
        lines += ["tell application \"Numbers\"", "tell table 1 of active sheet of front document"]
        for s in styles {
            guard let range = s["range"] as? String else { continue }
            lines.append("set r to range \"\(asText(range))\"")
            var font = s["font"] as? String
            if (s["bold"] as? Bool) == true { font = (font ?? "Helvetica Neue") + " Bold" }
            if let f = font { lines.append("set font name of r to \"\(asText(f))\"") }
            if let z = s["size"] as? NSNumber { lines.append("set font size of r to \(z.doubleValue)") }
            if let c = rgb(s["color"], scale: 257) { lines.append("set text color of r to \(c)") }
            if let c = rgb(s["fill"], scale: 257) { lines.append("set background color of r to \(c)") }
            if let a = s["align"] as? String, ["left", "center", "right"].contains(a) { lines.append("set alignment of r to \(a)") }
            if s["numberFormat"] != nil || s["italic"] != nil || s["autofit"] != nil { notes.append("number formats, italics and autofit aren't available in Numbers") }
        }
        lines += ["end tell", "end tell"]
    default:
        throw PilotError("format_cells works in Microsoft Excel and Numbers; bring one of them to the front first")
    }
    let note = notes.isEmpty ? "" : " (" + notes[0] + ")"
    lines.append("return \"Formatted \(styles.count) range\(styles.count == 1 ? "" : "s")\(asText(note))\"")
    return lines.joined(separator: "\n")
}

// Notes bodies are HTML.
func asHTML(_ s: String) -> String {
    s.replacingOccurrences(of: "&", with: "&amp;").replacingOccurrences(of: "<", with: "&lt;")
        .replacingOccurrences(of: ">", with: "&gt;").replacingOccurrences(of: "\n", with: "<br>")
}

// scriptFor builds the fixed script for one action. The model only fills in
// text; it never writes AppleScript, and none of these send anything.
func scriptFor(_ cmd: String, _ args: [String: Any]) throws -> String {
    func str(_ k: String) -> String { ((args[k] as? String) ?? "").trimmingCharacters(in: .whitespacesAndNewlines) }
    switch cmd {
    case "mailDraft":
        var lines = ["tell application \"Mail\"",
                     "set m to make new outgoing message with properties {subject:\"\(asText(str("subject")))\", content:\"\(asText(str("body")))\", visible:true}"]
        for addr in str("to").split(whereSeparator: { $0 == "," || $0 == ";" }) {
            let a = addr.trimmingCharacters(in: .whitespaces)
            if !a.isEmpty {
                lines.append("tell m to make new to recipient at end of to recipients with properties {address:\"\(asText(a))\"}")
            }
        }
        lines += ["activate", "end tell", "return \"draft\""]
        return lines.joined(separator: "\n")
    case "newNote":
        let title = str("title"), body = str("body")
        guard !title.isEmpty || !body.isEmpty else { throw PilotError("give the note a title or some text") }
        let html = "<h1>\(asHTML(title))</h1>\(asHTML(body))"
        return "tell application \"Notes\"\nmake new note with properties {body:\"\(asText(html))\"}\nend tell\nreturn \"note\""
    case "appendNote":
        // Adds a line to the end of the one note with this title. Clicking
        // into a note and typing missed the body in the test set.
        let title = str("title"), text = str("text")
        guard !title.isEmpty, !text.isEmpty else { throw PilotError("give the note's title and the text to add") }
        let t = asText(title)
        return """
        tell application "Notes"
        set found to (every note whose name is "\(t)")
        if (count of found) is 0 then set found to (every note whose name contains "\(t)")
        if (count of found) is 0 then return "none"
        if (count of found) > 1 then return "many"
        set n to item 1 of found
        set body of n to (body of n) & "<div>\(asText(asHTML(text)))</div>"
        return "ok|" & (name of n)
        end tell
        """
    case "fillCells":
        return try fillCellsScript(str("start"), (args["rows"] as? [[String]]) ?? [])
    case "filledCells":
        return try filledCellsScript(str("start"), (args["rows"] as? [[String]]) ?? [])
    case "formatCells":
        return try formatCellsScript((args["styles"] as? [[String: Any]]) ?? [])
    case "addReminder":
        let title = str("title")
        guard !title.isEmpty else { throw PilotError("say what to be reminded of") }
        var props = "name:\"\(asText(title))\""
        let notes = str("notes")
        if !notes.isEmpty { props += ", body:\"\(asText(notes))\"" }
        return "tell application \"Reminders\"\nmake new reminder with properties {\(props)}\nend tell\nreturn \"reminder\""
    case "readPage":
        // The page in front, as text, straight from the browser: much faster
        // and more complete than reading it off the screen.
        let bundle = frontmostApp()?.bundleIdentifier ?? ""
        switch bundle {
        case "com.apple.Safari", "com.apple.SafariTechnologyPreview":
            let name = bundle == "com.apple.Safari" ? "Safari" : "Safari Technology Preview"
            return "tell application \"\(name)\"\nset d to front document\nreturn (URL of d) & linefeed & (name of d) & linefeed & (text of d)\nend tell"
        case "com.google.Chrome", "com.brave.Browser", "com.microsoft.edgemac":
            let name = ["com.google.Chrome": "Google Chrome", "com.brave.Browser": "Brave Browser", "com.microsoft.edgemac": "Microsoft Edge"][bundle]!
            return "tell application \"\(name)\"\nset t to active tab of front window\nreturn (URL of t) & linefeed & (title of t) & linefeed & (execute t javascript \"document.body.innerText\")\nend tell"
        default:
            throw PilotError("read_page works in Safari, Chrome, Brave and Edge. Use look for other apps")
        }
    case "addEvent":
        let title = str("title")
        guard !title.isEmpty else { throw PilotError("give the event a title") }
        func num(_ k: String) -> Int { (args[k] as? Int) ?? Int((args[k] as? Double) ?? 0) }
        let (y, mo, d, h, mi) = (num("year"), num("month"), num("day"), num("hour"), num("minute"))
        guard y > 2000, (1...12).contains(mo), (1...31).contains(d), (0...23).contains(h), (0...59).contains(mi) else {
            throw PilotError("give the start as a date and time, like 2026-12-28 15:00")
        }
        let minutes = max(5, num("minutes") == 0 ? 60 : num("minutes"))
        var props = "summary:\"\(asText(title))\", start date:s, end date:(s + \(minutes) * minutes)"
        let notes = str("notes")
        if !notes.isEmpty { props += ", description:\"\(asText(notes))\"" }
        let cal = str("calendar")
        let target = cal.isEmpty ? "first calendar whose writable is true" : "calendar \"\(asText(cal))\""
        return """
        set s to current date
        set day of s to 1
        set year of s to \(y)
        set month of s to \(mo)
        set day of s to \(d)
        set hours of s to \(h)
        set minutes of s to \(mi)
        set seconds of s to 0
        tell application "Calendar"
        tell \(target) to make new event at end of events with properties {\(props)}
        end tell
        return "event"
        """
    default:
        throw PilotError("unknown script \(cmd)")
    }
}

func runScript(_ src: String) throws -> String {
    guard let script = NSAppleScript(source: src) else { throw PilotError("couldn't build the script") }
    var err: NSDictionary?
    let out = script.executeAndReturnError(&err)
    if let e = err {
        let msg = (e[NSAppleScript.errorMessage] as? String) ?? "the script failed"
        let code = (e[NSAppleScript.errorNumber] as? Int) ?? 0
        if msg.localizedCaseInsensitiveContains("JavaScript") && msg.localizedCaseInsensitiveContains("Apple Events") {
            throw PilotError("the browser blocks reading pages. In the browser, turn on View > Developer > Allow JavaScript from Apple Events, or use look")
        }
        if code == -1743 {
            throw PilotError("macOS blocked it. Allow Owlbright Pilot under System Settings > Privacy & Security > Automation")
        }
        throw PilotError(msg)
    }
    return out.stringValue ?? ""
}

// MARK: - Menu bar icon
//
// Shows whether Pilot is ready, working or waiting for you, and gives a way
// in that doesn't depend on remembering the hotkey.

final class MenuBarItem: NSObject {
    let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    let menu = NSMenu()
    let state = NSMenuItem(title: L("Pilot is ready"), action: nil, keyEquivalent: "")
    let stopItem = NSMenuItem(title: L("Stop"), action: nil, keyEquivalent: "")

    override init() {
        super.init()
        state.isEnabled = false
        let open = NSMenuItem(title: L("Open Pilot  (⌥Space)"), action: #selector(openBar), keyEquivalent: "")
        open.target = self
        stopItem.target = self
        stopItem.action = #selector(stop)
        let main = NSMenuItem(title: L("Open Owlbright"), action: #selector(openMain), keyEquivalent: "")
        main.target = self
        menu.items = [state, .separator(), open, stopItem, .separator(), main]
        menu.autoenablesItems = false
        item.menu = menu
        refresh()
    }

    func refresh() {
        let name: String
        if bar?.asking == true {
            state.title = L("Pilot needs you")
            name = "exclamationmark.bubble.fill"
        } else if liveAudio?.liveOn == true {
            state.title = L("Pilot Live is on")
            name = "waveform.circle.fill"
        } else if bar?.running == true {
            state.title = L("Pilot is working")
            name = "cursorarrow.motionlines"
        } else {
            state.title = L("Pilot is ready")
            name = "cursorarrow.rays"
        }
        let img = NSImage(systemSymbolName: name, accessibilityDescription: state.title)
        img?.isTemplate = true
        item.button?.image = img
        item.button?.toolTip = state.title
        stopItem.isEnabled = bar?.running == true || liveAudio?.liveOn == true
    }

    @objc func openBar() {
        bar.show(focus: true)
        emit("summon")
    }
    @objc func stop() { emit("stop") }
    @objc func openMain() { emit("open_main") }
}

var menuBar: MenuBarItem! = nil

// MARK: - Privacy, text recognition, number badges, approval pictures
//
// Owlbright sends privacy settings with each request: hideApps (names or
// bundle IDs left out of every capture and never read) and onlyApp (private
// mode: only that app's windows are captured and read).

func appNameMatches(_ have: String, _ want: String) -> Bool {
    let h = have.lowercased(), w = want.lowercased()
    return !h.isEmpty && !w.isEmpty && (h == w || h.hasSuffix(" " + w) || w.hasSuffix(" " + h))
}

func appInList(_ list: [String], name: String, bundle: String) -> Bool {
    for raw in list {
        var n = raw.trimmingCharacters(in: .whitespaces).lowercased()
        if n.hasSuffix(".app") { n.removeLast(4) }
        if n.isEmpty { continue }
        if !bundle.isEmpty && n == bundle.lowercased() { return true }
        if appNameMatches(name, n) { return true }
    }
    return false
}

func privacyLists(_ args: [String: Any]) -> (hide: [String], only: String) {
    ((args["hideApps"] as? [String]) ?? [], ((args["onlyApp"] as? String) ?? "").trimmingCharacters(in: .whitespaces))
}

func appIsHidden(name: String, bundle: String, _ args: [String: Any]) -> Bool {
    let (hide, only) = privacyLists(args)
    if !hide.isEmpty && appInList(hide, name: name, bundle: bundle) { return true }
    if !only.isEmpty && !appInList([only], name: name, bundle: bundle) { return true }
    return false
}

// hiddenTree answers a tree request for a hidden app without reading it.
func hiddenTree(_ app: NSRunningApplication, _ args: [String: Any]) -> [String: Any]? {
    guard appIsHidden(name: app.localizedName ?? "", bundle: app.bundleIdentifier ?? "", args) else { return nil }
    elementsLock.lock()
    lastElements = []
    elementsLock.unlock()
    return ["app": app.localizedName ?? "", "bundleId": app.bundleIdentifier ?? "", "pid": Int(app.processIdentifier),
            "hidden": true, "window": "", "nodes": [Any](), "truncated": false, "secureInput": IsSecureEventInputEnabled()]
}

// captureFilter leaves out Pilot's own windows and hidden apps, or in
// private mode captures only the private app's windows (the rest is black).
func captureFilter(_ content: SCShareableContent, _ display: SCDisplay, _ args: [String: Any]) -> SCContentFilter {
    let (hide, only) = privacyLists(args)
    if !only.isEmpty {
        let wins = content.windows.filter { w in
            guard let a = w.owningApplication, a.processID != getpid() else { return false }
            return appInList([only], name: a.applicationName, bundle: a.bundleIdentifier)
        }
        return SCContentFilter(display: display, including: wins)
    }
    let out = content.windows.filter { w in
        guard let a = w.owningApplication else { return false }
        if a.processID == getpid() { return true }
        return !hide.isEmpty && appInList(hide, name: a.applicationName, bundle: a.bundleIdentifier)
    }
    return SCContentFilter(display: display, excludingWindows: out)
}

// secureRects are the password fields on screen, in screen points: those in
// the newest element list and the focused field. Captures paint them black,
// so what is typed in a password field (dots, its length, a shown password)
// never goes to a model or into text recognition.
func secureRects() -> [CGRect] { secureRectsChecked().0 }

// secureRectsChecked also says whether a secret field has the keyboard but
// its place on screen is unknown: then nothing is captured at all.
func secureRectsChecked() -> ([CGRect], Bool) {
    var out: [CGRect] = []
    var unknown = false
    for el in lastElements where isSecure(el) {
        if let f = frameOf(el), f.width > 0, f.height > 0 { out.append(f) }
    }
    if AXIsProcessTrusted() {
        var focused: CFTypeRef?
        if AXUIElementCopyAttributeValue(systemWide, kAXFocusedUIElementAttribute as CFString, &focused) == .success,
           let f = focused, CFGetTypeID(f) == AXUIElementGetTypeID() {
            let el = f as! AXUIElement
            if isSecure(el) {
                if let r = frameOf(el), r.width > 0, r.height > 0 { out.append(r) } else { unknown = true }
            }
        }
    }
    return (out, unknown)
}

// blackOut paints rects (screen points) black on an image of `area`.
func blackOut(_ image: CGImage, _ rects: [CGRect], area: CGRect) -> CGImage {
    let hits = rects.map { $0.insetBy(dx: -4, dy: -4).intersection(area) }.filter { !$0.isNull && $0.width > 0 }
    guard !hits.isEmpty, area.width > 0, area.height > 0,
          let ctx = CGContext(data: nil, width: image.width, height: image.height, bitsPerComponent: 8, bytesPerRow: 0,
                              space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else { return image }
    let sx = CGFloat(image.width) / area.width, sy = CGFloat(image.height) / area.height
    ctx.draw(image, in: CGRect(x: 0, y: 0, width: image.width, height: image.height))
    ctx.setFillColor(CGColor(red: 0, green: 0, blue: 0, alpha: 1))
    for r in hits {
        // Image rows go up from the bottom; screen points go down from the top.
        let x = (r.minX - area.minX) * sx
        let y = CGFloat(image.height) - (r.maxY - area.minY) * sy
        ctx.fill(CGRect(x: x, y: y, width: r.width * sx, height: r.height * sy))
    }
    return ctx.makeImage() ?? image
}

// captureRegion grabs part of the screen (rect in screen points) as an
// image, at up to `scale` pixels per point.
func captureRegion(_ rect: CGRect, scale: CGFloat, args: [String: Any], _ done: @escaping (Result<(CGImage, CGRect), PilotError>) -> Void) {
    guard CGPreflightScreenCaptureAccess() else {
        done(.failure(PilotError("Owlbright Pilot doesn't have Screen Recording permission")))
        return
    }
    let displayID = displayFor(point: center(rect))
    let bounds = CGDisplayBounds(displayID)
    let region = rect.intersection(bounds)
    guard !region.isNull, region.width >= 4, region.height >= 4 else {
        done(.failure(PilotError("that part of the screen isn't on a display")))
        return
    }
    let (secrets, secretHidden) = secureRectsChecked()
    if secretHidden {
        done(.failure(PilotError("no screenshot: a password or code field has the keyboard and its place on screen is unknown, so nothing was captured. Use the element list, or ask the user")))
        return
    }
    Task {
        do {
            let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
            guard let display = content.displays.first(where: { $0.displayID == displayID }) ?? content.displays.first else {
                done(.failure(PilotError("no display to capture")))
                return
            }
            let config = SCStreamConfiguration()
            config.sourceRect = CGRect(x: region.minX - bounds.minX, y: region.minY - bounds.minY, width: region.width, height: region.height)
            let s = min(scale, 3000 / region.width, 3000 / region.height)
            config.width = max(4, Int(region.width * s))
            config.height = max(4, Int(region.height * s))
            config.showsCursor = false
            let image = blackOut(try await SCScreenshotManager.captureImage(contentFilter: captureFilter(content, display, args), configuration: config), secrets, area: region)
            done(.success((image, region)))
        } catch {
            done(.failure(PilotError("capture failed: \(error.localizedDescription)")))
        }
    }
}

// ocr reads the text in the front window (or args["rect"]) with Apple
// Vision, on this Mac. Boxes come back in screen points.
func ocr(_ args: [String: Any], _ done: @escaping (Result<[String: Any], PilotError>) -> Void) {
    var region = CGDisplayBounds(CGMainDisplayID())
    if let r = args["rect"] as? [NSNumber], r.count == 4 {
        region = CGRect(x: r[0].doubleValue, y: r[1].doubleValue, width: r[2].doubleValue, height: r[3].doubleValue)
    } else if AXIsProcessTrusted(), let app = frontmostApp() {
        let appEl = AXUIElementCreateApplication(app.processIdentifier)
        if let w = attr(appEl, kAXFocusedWindowAttribute), let f = frameOf(w as! AXUIElement), f.width > 20, f.height > 20 {
            region = f
        } else {
            region = CGDisplayBounds(displayFor(point: region.origin))
        }
    }
    captureRegion(region, scale: 2, args: args) { r in
        switch r {
        case .failure(let e): done(.failure(e))
        case .success(let (image, area)):
            let req = VNRecognizeTextRequest()
            req.recognitionLevel = .accurate
            req.usesLanguageCorrection = true
            if #available(macOS 13.0, *) { req.automaticallyDetectsLanguage = true }
            do {
                try VNImageRequestHandler(cgImage: image, options: [:]).perform([req])
            } catch {
                done(.failure(PilotError("text recognition failed: \(error.localizedDescription)")))
                return
            }
            var items: [[String: Any]] = []
            for obs in req.results ?? [] {
                guard let c = obs.topCandidates(1).first else { continue }
                let bb = obs.boundingBox // normalized, origin at the bottom left
                let x = area.minX + bb.minX * area.width
                let y = area.minY + (1 - bb.maxY) * area.height
                items.append(["text": c.string, "conf": Double(c.confidence),
                              "frame": [Int(x.rounded()), Int(y.rounded()), Int((bb.width * area.width).rounded()), Int((bb.height * area.height).rounded())]])
            }
            items.sort {
                let a = $0["frame"] as! [Int], b = $1["frame"] as! [Int]
                return abs(a[1] - b[1]) > 6 ? a[1] < b[1] : a[0] < b[0]
            }
            done(.success(["items": items, "rect": [Int(area.minX), Int(area.minY), Int(area.width), Int(area.height)]]))
        }
    }
}

// ownerAt names the app whose window is under a point (top-most first).
func ownerAt(_ p: CGPoint) -> [String: Any] {
    guard let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] else { return [:] }
    for w in list {
        guard let pid = w[kCGWindowOwnerPID as String] as? Int32, pid != getpid() else { continue }
        let layer = (w[kCGWindowLayer as String] as? Int) ?? 0
        let alpha = (w[kCGWindowAlpha as String] as? Double) ?? 1
        if layer >= 24 || alpha <= 0.01 { continue } // menu bar, status items, invisible windows
        guard let bd = w[kCGWindowBounds as String] as? NSDictionary, let r = CGRect(dictionaryRepresentation: bd), r.contains(p) else { continue }
        let app = NSRunningApplication(processIdentifier: pid)
        return ["app": app?.localizedName ?? (w[kCGWindowOwnerName as String] as? String ?? ""), "bundleId": app?.bundleIdentifier ?? ""]
    }
    return [:]
}

// Numbered badges over controls, so the user can say "click 3". The window
// ignores the mouse; badges go after 30 seconds or when cleared.
final class BadgeOverlay {
    var windows: [(NSWindow, NSScreen)] = []
    var timer: Timer?

    func rebuild() {
        for (w, _) in windows { w.orderOut(nil) }
        windows = NSScreen.screens.map { screen in
            let w = NSWindow(contentRect: screen.frame, styleMask: [.borderless], backing: .buffered, defer: false)
            w.level = NSWindow.Level(rawValue: NSWindow.Level.statusBar.rawValue + 1)
            w.backgroundColor = .clear
            w.isOpaque = false
            w.hasShadow = false
            w.ignoresMouseEvents = true
            w.collectionBehavior = [.canJoinAllSpaces, .stationary, .fullScreenAuxiliary, .ignoresCycle]
            w.setAccessibilityElement(false)
            let v = OverlayView(frame: NSRect(origin: .zero, size: screen.frame.size))
            v.wantsLayer = true
            w.contentView = v
            w.setFrame(screen.frame, display: false)
            return (w, screen)
        }
    }

    func show(_ items: [[String: Any]]) {
        clear()
        rebuild()
        guard let mainH = NSScreen.screens.first?.frame.height else { return }
        var used = Set<Int>()
        for it in items {
            func n(_ k: String) -> CGFloat { CGFloat((it[k] as? NSNumber)?.doubleValue ?? 0) }
            let num = (it["n"] as? NSNumber)?.intValue ?? 0
            // Top left corner of the control, in Cocoa coordinates.
            let cocoa = CGPoint(x: n("x"), y: mainH - n("y"))
            guard let (w, screen) = windows.first(where: { $0.1.frame.contains(CGPoint(x: cocoa.x + 1, y: cocoa.y - 1)) }),
                  let root = w.contentView?.layer else { continue }
            var local = CGPoint(x: cocoa.x - screen.frame.minX, y: screen.frame.maxY - cocoa.y)
            // Nudge badges that would sit on one another.
            var key = Int(local.x / 8) * 10_000 + Int(local.y / 8)
            while used.contains(key) { local.x += 14; key += 10_000 }
            used.insert(key)
            let text = CATextLayer()
            text.string = "\(num)"
            text.font = NSFont.monospacedDigitSystemFont(ofSize: 11, weight: .bold)
            text.fontSize = 11
            text.alignmentMode = .center
            text.foregroundColor = NSColor.white.cgColor
            text.contentsScale = w.backingScaleFactor
            let width = CGFloat(max(18, 8 + 7 * "\(num)".count))
            let holder = CALayer()
            holder.frame = CGRect(x: max(0, local.x - 4), y: max(0, local.y - 4), width: width, height: 16)
            holder.backgroundColor = Owl.purple.cgColor
            holder.cornerRadius = 5
            holder.borderColor = NSColor.white.withAlphaComponent(0.9).cgColor
            holder.borderWidth = 1
            holder.shadowColor = NSColor.black.cgColor
            holder.shadowOpacity = 0.35
            holder.shadowRadius = 2
            holder.shadowOffset = .zero
            text.frame = CGRect(x: 0, y: 1, width: width, height: 14)
            holder.addSublayer(text)
            root.addSublayer(holder)
            w.orderFrontRegardless()
        }
        timer = Timer.scheduledTimer(withTimeInterval: 30, repeats: false) { [weak self] _ in self?.clear() }
    }

    func clear() {
        timer?.invalidate()
        timer = nil
        for (w, _) in windows {
            w.contentView?.layer?.sublayers?.forEach { $0.removeFromSuperlayer() }
            w.orderOut(nil)
        }
    }
}

var badges: BadgeOverlay! = nil

// The approval card's picture of the target and its countdown.
var askImage: NSImageView? = nil
var askNote: NSTextField? = nil
var askTimer: Timer? = nil
var askGen = 0

func askExtras(_ args: [String: Any]) {
    askExtrasEnd()
    askGen += 1
    let gen = askGen
    guard let stack = bar.card.panel.contentView?.subviews.compactMap({ $0 as? NSStackView }).first else { return }
    if askImage == nil {
        let iv = NSImageView()
        iv.imageScaling = .scaleProportionallyDown
        iv.wantsLayer = true
        iv.layer?.cornerRadius = 8
        iv.layer?.masksToBounds = true
        iv.layer?.borderColor = NSColor.white.withAlphaComponent(0.15).cgColor
        iv.layer?.borderWidth = 1
        iv.translatesAutoresizingMaskIntoConstraints = false
        let note = NSTextField(labelWithString: "")
        note.font = .systemFont(ofSize: 12)
        note.textColor = .secondaryLabelColor
        note.lineBreakMode = .byTruncatingTail
        let at = min(2, stack.arrangedSubviews.count)
        stack.insertArrangedSubview(iv, at: at)
        stack.insertArrangedSubview(note, at: at + 1)
        NSLayoutConstraint.activate([
            iv.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -36),
            iv.heightAnchor.constraint(equalToConstant: 120),
            note.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -36),
        ])
        askImage = iv
        askNote = note
    }
    askImage?.isHidden = true
    let label = ((args["label"] as? String) ?? "").trimmingCharacters(in: .whitespaces)
    let base = label.isEmpty ? "" : L("On “{label}”").replacingOccurrences(of: "{label}", with: label)
    var left = (args["timeout"] as? NSNumber)?.intValue ?? 0
    func render() {
        var parts: [String] = []
        if !base.isEmpty { parts.append(base) }
        if left > 0 { parts.append(L("Skipping in {n} s unless you answer").replacingOccurrences(of: "{n}", with: String(left))) }
        askNote?.stringValue = parts.joined(separator: " · ")
        askNote?.isHidden = parts.isEmpty
    }
    render()
    if left > 0 {
        askTimer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { t in
            left -= 1
            if left <= 0 { t.invalidate() } // Owlbright skips the step itself
            render()
        }
    }
    replaceCard()
    guard let c = args["crop"] as? [NSNumber], c.count == 4 else { return }
    let target = CGRect(x: c[0].doubleValue, y: c[1].doubleValue, width: c[2].doubleValue, height: c[3].doubleValue)
    // Show some of what is around the target: at least 360 by 120 points.
    let w = max(360, target.width + 120), h = max(120, target.height + 60)
    let crop = CGRect(x: target.midX - w / 2, y: target.midY - h / 2, width: w, height: h)
    captureRegion(crop, scale: 2, args: args) { r in
        guard case .success(let (image, area)) = r else { return }
        DispatchQueue.main.async {
            guard gen == askGen, bar.asking else { return }
            let size = NSSize(width: area.width, height: area.height)
            let img = NSImage(size: size)
            img.lockFocus()
            NSImage(cgImage: image, size: size).draw(in: NSRect(origin: .zero, size: size))
            // Ring the target; image coordinates start at the bottom left.
            let t = CGRect(x: target.minX - area.minX, y: area.maxY - target.maxY, width: target.width, height: target.height)
            let ring = t.width < 4 ? NSBezierPath(ovalIn: NSRect(x: t.midX - 14, y: t.midY - 14, width: 28, height: 28))
                                   : NSBezierPath(roundedRect: t.insetBy(dx: -4, dy: -4), xRadius: 6, yRadius: 6)
            Owl.purple.setStroke()
            ring.lineWidth = 3
            ring.stroke()
            img.unlockFocus()
            askImage?.image = img
            askImage?.isHidden = false
            replaceCard()
        }
    }
}

func replaceCard() {
    bar.card.panel.contentView?.layoutSubtreeIfNeeded()
    bar.card.place(near: overlay.lastPoint, avoiding: bar.panel.frame)
}

func askExtrasEnd() {
    askGen += 1
    askTimer?.invalidate()
    askTimer = nil
    askImage?.isHidden = true
    askImage?.image = nil
    askNote?.isHidden = true
}

// While the microphone is listening and words have been heard: Esc throws
// them away and Return sends them right away.
func voiceKey(_ sel: Selector) -> Bool {
    guard let v = voice, v.on, !bar.asking, !v.heard.isEmpty else { return false }
    if sel == #selector(NSResponder.cancelOperation(_:)) { v.discard(); return true }
    if sel == #selector(NSResponder.insertNewline(_:)) { v.finish(); return true }
    return false
}

func voiceKeyDown(_ code: UInt16) -> Bool {
    if code == UInt16(kVK_Escape) { return voiceKey(#selector(NSResponder.cancelOperation(_:))) }
    if code == UInt16(kVK_Return) || code == UInt16(kVK_ANSI_KeypadEnter) { return voiceKey(#selector(NSResponder.insertNewline(_:))) }
    return false
}

extension Voice {
    // discard forgets what was said so far and keeps listening.
    func discard() {
        committed = ""
        recorder.reset()
        newSegment()
        bar.setPartial("")
        bar.setStatus(L("Cleared. Say it again, or press Esc to close."))
    }
}

// UtteranceRecorder keeps the microphone audio of one utterance as 16 kHz
// mono 16-bit samples and writes it as a WAV file. append runs on the
// audio thread, the rest on the main thread.
final class UtteranceRecorder {
    let lock = NSLock()
    var enabled = false
    var converter: AVAudioConverter?
    var inFormat: AVAudioFormat?
    let outFormat = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: 16_000, channels: 1, interleaved: true)!
    var samples = Data()
    let maxBytes = 16_000 * 2 * 90 // 90 seconds

    func append(_ buf: AVAudioPCMBuffer) {
        guard enabled, buf.frameLength > 0 else { return }
        if converter == nil || inFormat != buf.format {
            inFormat = buf.format
            converter = AVAudioConverter(from: buf.format, to: outFormat)
        }
        guard let conv = converter else { return }
        let cap = AVAudioFrameCount(Double(buf.frameLength) * 16_000 / buf.format.sampleRate) + 64
        guard let out = AVAudioPCMBuffer(pcmFormat: outFormat, frameCapacity: cap) else { return }
        var fed = false
        var err: NSError?
        conv.convert(to: out, error: &err) { _, status in
            if fed { status.pointee = .noDataNow; return nil }
            fed = true
            status.pointee = .haveData
            return buf
        }
        guard err == nil, out.frameLength > 0, let ch = out.int16ChannelData else { return }
        let bytes = Data(bytes: ch[0], count: Int(out.frameLength) * 2)
        lock.lock()
        samples.append(bytes)
        if samples.count > maxBytes { samples.removeFirst(samples.count - maxBytes) }
        lock.unlock()
    }

    func reset() {
        lock.lock()
        samples.removeAll(keepingCapacity: true)
        lock.unlock()
    }

    func keepLast(seconds: Double) {
        let keep = Int(seconds * 16_000) * 2
        lock.lock()
        if samples.count > keep { samples.removeFirst(samples.count - keep) }
        lock.unlock()
    }

    // write saves the utterance to a temporary WAV file (Owlbright deletes
    // it after use) and starts over. Nothing under half a second is saved.
    func write() -> String? {
        lock.lock()
        let pcm = samples
        samples.removeAll(keepingCapacity: true)
        lock.unlock()
        guard enabled, pcm.count >= 16_000 else { return nil }
        var wav = Data()
        func u32(_ v: UInt32) { var x = v.littleEndian; wav.append(Data(bytes: &x, count: 4)) }
        func u16(_ v: UInt16) { var x = v.littleEndian; wav.append(Data(bytes: &x, count: 2)) }
        wav.append("RIFF".data(using: .ascii)!)
        u32(UInt32(36 + pcm.count))
        wav.append("WAVEfmt ".data(using: .ascii)!)
        u32(16); u16(1); u16(1); u32(16_000); u32(32_000); u16(2); u16(16)
        wav.append("data".data(using: .ascii)!)
        u32(UInt32(pcm.count))
        wav.append(pcm)
        let path = NSTemporaryDirectory() + "owlbright-utterance-\(UUID().uuidString).wav"
        do { try wav.write(to: URL(fileURLWithPath: path), options: .atomic) } catch { return nil }
        return path
    }
}

// handleEyes runs the commands in this section. It returns false for any
// other command.
func handleEyes(_ id: Any?, _ cmd: String, _ args: [String: Any]) -> Bool {
    func num(_ k: String) -> Double? { (args[k] as? NSNumber)?.doubleValue }
    switch cmd {
    case "ocr":
        ocr(args) { r in
            switch r {
            case .success(let v): reply(id, v)
            case .failure(let e): fail(id, e.message)
            }
        }
    case "ownerAt":
        guard let x = num("x"), let y = num("y") else { fail(id, "ownerAt needs x and y"); return true }
        reply(id, ownerAt(CGPoint(x: x, y: y)))
    case "ui.badges":
        let items = (args["items"] as? [[String: Any]]) ?? []
        DispatchQueue.main.async {
            if badges == nil { badges = BadgeOverlay() }
            badges.show(items)
            reply(id, ["shown": items.count])
        }
    case "ui.badges.clear":
        DispatchQueue.main.async {
            badges?.clear()
            reply(id, [:])
        }
    default:
        return false
    }
    return true
}

// The app the user was working in before Pilot's own bar or approval card
// took the keyboard. Keys Pilot sends must go there, never to this helper:
// once, after an approval, a cmd+q meant for Finder reached the helper.
var lastOtherApp: NSRunningApplication? = nil

// Terminals run whatever is typed into them. Keys bound for one need the
// user's OK, which Owlbright passes as terminalOK. Checked here, on the app
// that really gets the keys, because the app's last element list can be
// stale or be Pilot's own bar.
let terminalBundleIDs: Set<String> = ["com.apple.Terminal", "com.googlecode.iterm2", "com.mitchellh.ghostty", "dev.warp.Warp-Stable",
    "dev.warp.Warp", "org.alacritty", "io.alacritty", "net.kovidgoyal.kitty", "com.github.wez.wezterm", "co.zeit.hyper",
    "org.tabby", "com.raphaelamorim.rio"]
let terminalNames: Set<String> = ["terminal", "iterm", "iterm2", "ghostty", "warp", "alacritty", "kitty", "wezterm", "hyper", "tabby", "rio"]

func terminalGuard(_ args: [String: Any]) throws {
    if (args["terminalOK"] as? Bool) == true { return }
    guard let a = frontmostApp(), a.processIdentifier != getpid() else { return }
    let name = a.localizedName ?? ""
    if terminalBundleIDs.contains(a.bundleIdentifier ?? "") || terminalNames.contains(name.lowercased()) {
        throw PilotError("TERMINAL: \(name) is a terminal in front; keys there need the user's OK")
    }
}

func giveFocusBack() {
    var active = false
    var other: NSRunningApplication? = nil
    DispatchQueue.main.sync {
        active = NSApp.isActive
        other = lastOtherApp
    }
    guard active, let app = other, !app.isTerminated else { return }
    _ = app.activate()
    for _ in 0..<15 { // up to 0.3 s for it to take the keyboard
        usleep(20_000)
        var still = true
        DispatchQueue.main.sync { still = NSApp.isActive }
        if !still { break }
    }
    usleep(80_000)
}

// MARK: - Main

// MARK: - Live mode audio
//
// Live mode streams the microphone to a realtime model (Gemini Live or
// OpenAI Realtime) through Owlbright. The audio is converted here to mono
// 16-bit PCM at the rate the provider wants (16 kHz for Gemini, 24 kHz for
// OpenAI) and sent as "audio" events in chunks of about 100 ms. A simple
// energy gate keeps silence off the wire: chunks go out while the user
// speaks, plus a little before (pre-roll) and after (so the provider's
// voice detection hears the pause that ends a turn). The microphone is open
// only while Live mode is on.

final class LiveAudio {
    var engine: AVAudioEngine?
    var liveOn = false          // Live mode state shown in the bar and menu bar (main thread)
    // Audio thread only:
    var converter: AVAudioConverter?
    var target: AVAudioFormat?
    var pending = Data()
    var preroll: [Data] = []
    var hangover = 0
    var noiseFloor: Float = -60
    var onset = Onset()
    var chunkBytes = 3200

    // start opens the microphone at the given output rate. It returns an
    // error message, or nil when audio is flowing.
    func start(rate: Int) -> String? {
        stop()
        let rate = rate == 24000 ? 24000 : 16000
        let e = AVAudioEngine()
        let input = e.inputNode
        let inFormat = input.outputFormat(forBus: 0)
        guard inFormat.sampleRate > 0, inFormat.channelCount > 0 else {
            return "no microphone is available"
        }
        guard let out = AVAudioFormat(commonFormat: .pcmFormatInt16, sampleRate: Double(rate), channels: 1, interleaved: true),
              let conv = AVAudioConverter(from: inFormat, to: out) else {
            return "couldn't set up audio conversion"
        }
        target = out
        converter = conv
        pending = Data()
        preroll = []
        hangover = 0
        noiseFloor = -60; onset = Onset()
        chunkBytes = rate / 10 * 2   // 100 ms of 16-bit mono
        input.installTap(onBus: 0, bufferSize: 2048, format: inFormat) { [weak self] buf, _ in
            self?.feed(buf, rate: rate)
        }
        e.prepare()
        do { try e.start() } catch {
            input.removeTap(onBus: 0)
            return "couldn't start the microphone: \(error.localizedDescription)"
        }
        engine = e
        return nil
    }

    func stop() {
        guard let e = engine else { return }
        e.inputNode.removeTap(onBus: 0)
        e.stop()
        engine = nil
    }

    // feed converts one microphone buffer and sends whole chunks. Audio thread.
    func feed(_ buf: AVAudioPCMBuffer, rate: Int) {
        guard let conv = converter, let target = target else { return }
        let cap = AVAudioFrameCount(Double(buf.frameLength) * target.sampleRate / buf.format.sampleRate) + 32
        guard let out = AVAudioPCMBuffer(pcmFormat: target, frameCapacity: cap) else { return }
        var given = false
        var err: NSError?
        conv.convert(to: out, error: &err) { _, status in
            if given { status.pointee = .noDataNow; return nil }
            given = true
            status.pointee = .haveData
            return buf
        }
        guard err == nil, out.frameLength > 0, let ch = out.int16ChannelData else { return }
        pending.append(Data(bytes: ch[0], count: Int(out.frameLength) * 2))
        while pending.count >= chunkBytes {
            let chunk = pending.prefix(chunkBytes)
            pending.removeFirst(chunkBytes)
            gate(Data(chunk), rate: rate)
        }
    }

    // gate decides whether a chunk is sent: speech louder than the tracked
    // noise floor by 12 dB, the 300 ms before it, and 800 ms after it.
    func gate(_ chunk: Data, rate: Int) {
        let n = chunk.count / 2
        var samples = [Float](repeating: 0, count: n)
        chunk.withUnsafeBytes { (p: UnsafeRawBufferPointer) in
            let s = p.bindMemory(to: Int16.self)
            for i in 0..<n { samples[i] = Float(s[i]) / 32768 }
        }
        let speech = n > 0 && samples.withUnsafeBufferPointer { onset.feed($0.baseAddress!, count: n, rate: Double(rate)) }
        if speech {
            for c in preroll { sendChunk(c, rate: rate) }
            preroll = []
            sendChunk(chunk, rate: rate)
            hangover = 8
        } else if hangover > 0 {
            hangover -= 1
            sendChunk(chunk, rate: rate)
        } else {
            preroll.append(chunk)
            if preroll.count > 3 { preroll.removeFirst() }
        }
    }

    func sendChunk(_ c: Data, rate: Int) {
        emit("audio", ["pcm": c.base64EncodedString(), "rate": rate])
    }

    // setLive shows whether Live mode is on (main thread).
    func setLive(_ on: Bool) {
        liveOn = on
        bar?.refreshLive()
        menuBar?.refresh()
        if !on { stop() }
    }
}

var liveAudio: LiveAudio! = nil

extension Bar {
    // installLiveButton adds the Live toggle to the bar's input row, before Go.
    func installLiveButton() {
        guard let row = go.superview as? NSStackView, let i = row.arrangedSubviews.firstIndex(of: go) else { return }
        let b = NSButton(title: "", target: self, action: #selector(liveToggle))
        b.isBordered = false
        b.bezelStyle = .regularSquare
        b.imagePosition = .imageOnly
        b.symbolConfiguration = .init(pointSize: 15, weight: .medium)
        b.image = NSImage(systemSymbolName: "waveform.circle", accessibilityDescription: "Live mode")
        b.contentTintColor = .secondaryLabelColor
        b.toolTip = L("Live mode: talk while Pilot watches the screen and works (off)")
        b.identifier = NSUserInterfaceItemIdentifier("live")
        b.setContentHuggingPriority(.required, for: .horizontal)
        row.insertArrangedSubview(b, at: i)
    }

    var liveButton: NSButton? {
        (go.superview as? NSStackView)?.arrangedSubviews.first { $0.identifier?.rawValue == "live" } as? NSButton
    }

    func refreshLive() {
        guard let b = liveButton else { return }
        let on = liveAudio?.liveOn == true
        b.image = NSImage(systemSymbolName: on ? "waveform.circle.fill" : "waveform.circle", accessibilityDescription: "Live mode")
        b.contentTintColor = on ? Owl.ok : .secondaryLabelColor
        b.toolTip = on ? L("Live mode is on: your voice and screen go to the Live model. Click or press Esc to turn it off.")
                       : L("Live mode: talk while Pilot watches the screen and works (off)")
    }

    @objc func liveToggle() { emit("live_toggle") }
}

// handleLive runs the Live mode commands on the main thread.
func handleLive(_ id: Any?, _ cmd: String, _ args: [String: Any]) {
    DispatchQueue.main.async {
        switch cmd {
        case "live.audio.start":
            let rate = (args["rate"] as? NSNumber)?.intValue ?? 16000
            if let err = liveAudio.start(rate: rate) {
                fail(id, err)
                return
            }
            reply(id, ["rate": rate])
        case "live.audio.stop":
            liveAudio.stop()
            reply(id, [:])
        case "ui.live":
            liveAudio.setLive((args["on"] as? Bool) ?? false)
            if let t = args["status"] as? String, !t.isEmpty { bar.setStatus(t) }
            reply(id, [:])
        default:
            fail(id, "unknown live command")
        }
    }
}

let app = NSApplication.shared
app.setActivationPolicy(.accessory)
bar = Bar()
overlay = Overlay()
voice = Voice()
liveAudio = LiveAudio()
menuBar = MenuBarItem()
bar.installLiveButton()
installHotKeys()
installMonitors()
lastOtherApp = NSWorkspace.shared.frontmostApplication.flatMap { $0.processIdentifier == getpid() ? nil : $0 }
NSWorkspace.shared.notificationCenter.addObserver(forName: NSWorkspace.didActivateApplicationNotification, object: nil, queue: .main) { note in
    if let a = note.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication, a.processIdentifier != getpid() {
        lastOtherApp = a
    }
}
// Stop when the screen locks: nobody is watching what Pilot does.
DistributedNotificationCenter.default().addObserver(forName: NSNotification.Name("com.apple.screenIsLocked"), object: nil, queue: .main) { _ in
    emit("screen_locked")
}
AXUIElementSetMessagingTimeout(systemWide, 1.5)

// Read requests on a background thread; quit when Owlbright goes away.
Thread.detachNewThread {
    while let line = readLine(strippingNewline: true) {
        guard let data = line.data(using: .utf8),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { continue }
        handle(obj)
    }
    exit(0)
}

// Top-level code runs in order and app.run() never returns, so every global
// must be set before it (scripts/build-helper.sh checks this). A global
// declared below it stayed zeroed and crashed the helper.
let steady = Steady()
var permHelp: PermHelp! = nil

emit("ready", ["accessibility": AXIsProcessTrusted(), "screen": CGPreflightScreenCaptureAccess()])
app.run()

// MARK: - Steady screen, focus while typing, end of speech, permission help
//
// settle.mark / settle: Owlbright asks for a small grey picture of the screen
// before an action and then waits until the screen stops changing, so it
// knows whether the action did anything (instead of a fixed pause).
// patch: before a click at a point, compare the area around it with the
// screenshot the model saw. shotRegion: a close-up for aiming.

struct Thumb {
    var px: [UInt8]
    let cols: Int, rows: Int
    // fine is the same capture at full size (one grey pixel per pixel), to
    // tell "nothing happened" from a small change such as a focus ring, a
    // few typed letters or a new tab title, which the cells average away.
    var fine: [UInt8] = []

    func fineChanged(_ o: Thumb, by: Int = 12) -> Int {
        guard !fine.isEmpty, o.fine.count == fine.count else { return -1 }
        var n = 0
        for i in 0..<fine.count where abs(Int(fine[i]) - Int(o.fine[i])) > by { n += 1 }
        return n
    }

    // make shrinks an image to cols x rows grey cells (each the average of
    // its area), so small things like a blinking caret barely count.
    static func make(_ img: CGImage, cols: Int, rows: Int) -> Thumb {
        var px = [UInt8](repeating: 0, count: cols * rows)
        px.withUnsafeMutableBytes { p in
            guard let ctx = CGContext(data: p.baseAddress, width: cols, height: rows, bitsPerComponent: 8, bytesPerRow: cols,
                                      space: CGColorSpaceCreateDeviceGray(), bitmapInfo: CGImageAlphaInfo.none.rawValue) else { return }
            ctx.interpolationQuality = .medium
            ctx.draw(img, in: CGRect(x: 0, y: 0, width: cols, height: rows))
        }
        return Thumb(px: px, cols: cols, rows: rows)
    }

    // changed counts cells that differ by more than `by` grey levels.
    func changed(_ o: Thumb, by: Int = 10) -> Int {
        guard o.px.count == px.count else { return px.count }
        var n = 0
        for i in 0..<px.count where abs(Int(px[i]) - Int(o.px[i])) > by { n += 1 }
        return n
    }
}

final class Steady {
    let lock = NSLock()
    var lastShot: CGImage?
    var lastArea = CGRect.zero
    var base: Thumb?
    var baseRect = CGRect.zero

    func setShot(_ img: CGImage, _ area: CGRect) {
        lock.lock(); lastShot = img; lastArea = area; lock.unlock()
    }

    func setBase(_ t: Thumb, _ rect: CGRect) {
        lock.lock(); base = t; baseRect = rect; lock.unlock()
    }

    // watchRect is the display with the focused window, without the menu bar
    // (its clock and status icons change on their own).
    func watchRect() -> CGRect {
        var anchor = CGPoint(x: CGDisplayBounds(CGMainDisplayID()).midX, y: CGDisplayBounds(CGMainDisplayID()).midY)
        if AXIsProcessTrusted(), let app = frontmostApp() {
            let appEl = AXUIElementCreateApplication(app.processIdentifier)
            if let w = attr(appEl, kAXFocusedWindowAttribute), let f = frameOf(w as! AXUIElement) { anchor = center(f) }
        }
        let b = CGDisplayBounds(displayFor(point: anchor))
        return CGRect(x: b.minX, y: b.minY + 40, width: b.width, height: max(40, b.height - 40))
    }

    func thumb(_ rect: CGRect, _ args: [String: Any]) async throws -> Thumb {
        let displayID = displayFor(point: center(rect))
        let bounds = CGDisplayBounds(displayID)
        let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
        guard let display = content.displays.first(where: { $0.displayID == displayID }) ?? content.displays.first else {
            throw PilotError("no display to capture")
        }
        let config = SCStreamConfiguration()
        config.sourceRect = CGRect(x: rect.minX - bounds.minX, y: rect.minY - bounds.minY, width: rect.width, height: rect.height)
        // About 3 points per pixel whatever the display: a fixed 384 pixels
        // was 13 points per pixel on a 5120-point ultrawide, and a changed
        // tab title vanished (a click that worked was reported as doing
        // nothing, and the model clicked again until it was stopped).
        let w = Int(min(1800, max(384, rect.width / 3)))
        config.width = w
        config.height = max(8, Int(Double(w) * rect.height / max(rect.width, 1)))
        config.showsCursor = false
        let img = try await SCScreenshotManager.captureImage(contentFilter: captureFilter(content, display, args), configuration: config)
        var t = Thumb.make(img, cols: 48, rows: max(4, Int(48 * rect.height / max(rect.width, 1))))
        t.fine = Thumb.make(img, cols: img.width, rows: img.height).px
        return t
    }
}


func handleSteady(_ id: Any?, _ cmd: String, _ args: [String: Any]) -> Bool {
    func num(_ k: String) -> Double? { (args[k] as? NSNumber)?.doubleValue }
    switch cmd {
    case "settle.mark":
        guard CGPreflightScreenCaptureAccess() else { reply(id, ["ok": false]); return true }
        let rect = steady.watchRect()
        Task {
            do {
                let t = try await steady.thumb(rect, args)
                steady.setBase(t, rect)
                reply(id, ["ok": true])
            } catch { reply(id, ["ok": false]) }
        }
    case "settle":
        steady.lock.lock(); let base = steady.base; let rect = steady.baseRect; steady.base = nil; steady.lock.unlock()
        guard let base = base else { reply(id, ["ok": false]); return true }
        let quiet = (num("quietMs") ?? 200) / 1000, maxWait = (num("maxMs") ?? 900) / 1000
        Task {
            let t0 = Date()
            var prev: Thumb? = nil, cur = base
            var stillSince: Date? = nil
            try? await Task.sleep(nanoseconds: 60_000_000)
            while true {
                guard let t = try? await steady.thumb(rect, args) else { break }
                cur = t
                let now = Date()
                if let p = prev, p.changed(t) <= 1 {
                    if stillSince == nil { stillSince = now }
                    // Nothing changed yet: give a slow app a little longer to react.
                    let need = base.changed(t) > 0 ? quiet : max(quiet, 0.45)
                    if now.timeIntervalSince(stillSince!) >= need { break }
                } else {
                    stillSince = nil
                }
                prev = t
                if now.timeIntervalSince(t0) >= maxWait { break }
                try? await Task.sleep(nanoseconds: 50_000_000)
            }
            reply(id, ["ok": true, "changed": base.changed(cur), "total": cur.px.count, "fine": base.fineChanged(cur),
                       "ms": Int(Date().timeIntervalSince(t0) * 1000)])
        }
    case "patch":
        guard let x = num("x"), let y = num("y") else { fail(id, "patch needs x and y"); return true }
        steady.lock.lock(); let shot = steady.lastShot; let area = steady.lastArea; steady.lock.unlock()
        guard let shot = shot, area.width > 0 else { reply(id, ["ok": false]); return true }
        let rect = CGRect(x: x - 32, y: y - 18, width: 64, height: 36).intersection(area)
        guard !rect.isNull, rect.width >= 8, rect.height >= 8 else { reply(id, ["ok": false]); return true }
        let sx = CGFloat(shot.width) / area.width, sy = CGFloat(shot.height) / area.height
        let crop = CGRect(x: (rect.minX - area.minX) * sx, y: (rect.minY - area.minY) * sy, width: rect.width * sx, height: rect.height * sy)
        guard let then = shot.cropping(to: crop) else { reply(id, ["ok": false]); return true }
        captureRegion(rect, scale: sx, args: args) { r in
            guard case .success(let (now, _)) = r else { reply(id, ["ok": false]); return }
            let a = Thumb.make(then, cols: 16, rows: 10), b = Thumb.make(now, cols: 16, rows: 10)
            // The pointer may sit on the spot in one picture and not the
            // other; it covers well under a third of the cells.
            let changed = a.changed(b, by: 24)
            reply(id, ["ok": true, "same": changed * 10 < a.px.count * 3, "changed": changed])
        }
    case "shotRegion":
        guard let r = args["rect"] as? [NSNumber], r.count == 4 else { fail(id, "shotRegion needs rect"); return true }
        let rect = CGRect(x: r[0].doubleValue, y: r[1].doubleValue, width: r[2].doubleValue, height: r[3].doubleValue)
        captureRegion(rect, scale: CGFloat(num("scale") ?? 2), args: args) { res in
            switch res {
            case .failure(let e): fail(id, e.message)
            case .success(let (img, region)):
                let path = NSTemporaryDirectory() + "owlbright-zoom-\(UUID().uuidString).jpg"
                guard let data = NSBitmapImageRep(cgImage: img).representation(using: .jpeg, properties: [.compressionFactor: 0.8]),
                      (try? data.write(to: URL(fileURLWithPath: path))) != nil else { fail(id, "couldn't save the close-up"); return }
                reply(id, ["path": path, "width": img.width, "height": img.height,
                           "rect": [region.minX, region.minY, region.width, region.height]])
            }
        }
    case "ui.permhelp":
        let pane = (args["pane"] as? String) ?? "accessibility"
        DispatchQueue.main.async {
            if permHelp == nil { permHelp = PermHelp() }
            permHelp.show(pane: pane)
            reply(id, [:])
        }
    case "ui.permhelp.hide":
        DispatchQueue.main.async { permHelp?.hide(); reply(id, [:]) }
    default:
        return false
    }
    return true
}

// Typing checks the keyboard focus again every 20 characters, so a pop-up,
// a notification or a new window that takes focus mid-word doesn't get the
// rest of the text.

struct FocusMark {
    let pid: pid_t?
    let el: AXUIElement?
    let role: String
    let frame: CGRect?

    static func now() -> FocusMark {
        let pid = NSWorkspace.shared.frontmostApplication?.processIdentifier
        var el: AXUIElement? = nil
        if AXIsProcessTrusted(), let f = attr(systemWide, kAXFocusedUIElementAttribute), CFGetTypeID(f) == AXUIElementGetTypeID() {
            el = (f as! AXUIElement)
        }
        return FocusMark(pid: pid, el: el, role: el.map { attrString($0, kAXRoleAttribute) } ?? "", frame: el.flatMap { frameOf($0) })
    }

    // check throws when the focus is no longer where typing started.
    func check(typed: Int, of total: Int) throws {
        if focusedIsSecure() {
            throw PilotError("the keyboard focus moved to a password field after \(typed) of \(total) characters, so typing stopped. Owlbright never types passwords")
        }
        let now = FocusMark.now()
        if let p = pid, let q = now.pid, p != q {
            let name = NSRunningApplication(processIdentifier: q)?.localizedName ?? "another app"
            throw PilotError("\(name) came to the front after \(typed) of \(total) characters, so typing stopped before the rest went there. Look at the screen again")
        }
        guard let a = el, let b = now.el else { return }
        if CFEqual(a, b) { return }
        // Browsers can hand out a new reference for the same field: the same
        // role in the same place counts as the same field.
        if now.role == role, let f = frame, let g = now.frame, abs(f.minX - g.minX) < 4, abs(f.minY - g.minY) < 4 { return }
        throw PilotError("the keyboard focus moved to another place after \(typed) of \(total) characters, so typing stopped. Look at the screen again")
    }
}

// isSecretField: fields for one-time codes, PINs, card numbers, recovery
// phrases and keys, treated like password fields.
enum Secrets {
    static let re = try! NSRegularExpression(pattern: #"(?i)\b(one[- ]?time (pass)?code|otp|2fa|two[- ]factor|verification code|security code|pin( code)?|passcode|cvv|cvc|csc|card number|credit card|debit card|seed phrase|recovery (phrase|key|code)|secret key|private key|api key|access token|auth token)\b"#)
    static let textRoles: Set<String> = ["AXTextField", "AXComboBox", "AXSearchField"]

    static func matches(_ s: String) -> Bool {
        !s.isEmpty && re.firstMatch(in: s, range: NSRange(s.startIndex..., in: s)) != nil
    }

    static func isSecretField(_ el: AXUIElement) -> Bool {
        guard textRoles.contains(attrString(el, kAXRoleAttribute)) else { return false }
        for a in [kAXTitleAttribute, kAXDescriptionAttribute, kAXPlaceholderValueAttribute, kAXIdentifierAttribute as String, kAXHelpAttribute] {
            if matches(attrString(el, a as String)) { return true }
        }
        if let t = attr(el, kAXTitleUIElementAttribute), CFGetTypeID(t) == AXUIElementGetTypeID(), matches(attrString(t as! AXUIElement, kAXValueAttribute)) {
            return true
        }
        return false
    }
}

// End of speech by meaning. A complete short command ("scroll down",
// "click 3") is sent after a short pause; words that can't be the end
// ("click", an open quote, "and") wait much longer; answers like "yes" are
// quick. Kept free of audio code so --selftest can check it.
enum SpeechBoundary {
    static let quick: Set<String> = ["yes", "yeah", "yep", "no", "nope", "stop", "allow", "skip", "cancel", "ok", "okay", "allow all", "go ahead", "do it",
        "don't", "oui", "non", "arrête", "annule", "vas-y", "d'accord", "sí", "para", "cancela", "vale", "sim", "não", "pare",
        "sì", "basta", "ferma", "annulla", "va bene", "ja", "nein", "stopp", "abbrechen", "klar"]
    static let trailing: Set<String> = ["and", "then", "to", "with", "the", "a", "an", "for", "of", "in", "on", "that", "but", "or",
        "so", "my", "from", "into", "called", "named", "about", "at", "also", "um", "uh", "like", "wait", "actually",
        "mean", "instead", "sorry", "no", "et", "puis", "pour", "avec", "le", "la", "les", "un", "une", "de",
        "du", "des", "à", "dans", "sur", "que", "mais", "ou", "y", "luego", "para", "con", "el", "los",
        "las", "una", "en", "pero", "o", "e", "depois", "com", "os", "as", "uma", "na", "mas", "poi",
        "per", "il", "lo", "gli", "di", "ma", "und", "dann", "zu", "mit", "der", "die", "das", "ein",
        "eine", "für", "von", "im", "auf", "aber", "oder"]
    static let loneVerbs: Set<String> = ["click", "open", "type", "press", "go", "search", "find", "write", "send", "select", "show", "make", "create", "add",
        "delete", "move", "copy", "paste", "close", "scroll", "put", "set", "change", "reply", "email", "call", "tell", "say",
        "drag", "clique", "ouvre", "tape", "écris", "cherche", "envoie", "haz", "abre", "escribe", "busca", "envía", "clica", "abra",
        "escreva", "apri", "scrivi", "cerca", "invia", "klicke", "klick", "öffne", "schreib", "schreibe", "suche", "sende"]
    static let command = try! NSRegularExpression(pattern: #"^(scroll (up|down|left|right)( a bit| a little| more)?|(a bit|a little|a lot) more|more|next tab|previous tab|close (the |this )?tab|new tab|go back|go forward|show numbers|hide numbers|(click|tap) (on )?\d+|press (cmd|command|ctrl|control|option|alt|shift|return|enter|escape|esc|tab|space|delete|up|down|left|right)(\+\w+)*|undo|redo|copy|paste|select all|page (up|down)|zoom (in|out)|background mode|foreground mode)$"#)
    static let dictation: Set<String> = ["type", "write", "note", "email", "message", "reply", "tell", "say", "draft", "tape", "écris", "écrire", "réponds", "escribe",
        "responde", "escreva", "digite", "responda", "scrivi", "rispondi", "schreib", "schreibe", "antworte", "tippe"]

    static func clean(_ t: String) -> String {
        t.lowercased().trimmingCharacters(in: .punctuationCharacters.union(.whitespaces))
    }

    static func unfinished(_ t: String) -> Bool {
        let quotes = t.filter { $0 == "\"" }.count
        if quotes % 2 == 1 { return true }
        if t.contains("“") && !t.contains("”") { return true }
        let words = clean(t).split(separator: " ")
        return words.count == 1 && loneVerbs.contains(String(words[0]))
    }

    // pause is how long the user must be quiet before the words are sent.
    static func pause(_ t: String) -> TimeInterval {
        let lower = clean(t)
        if lower.isEmpty { return 1.6 }
        if quick.contains(lower) { return 0.7 }
        if unfinished(t) { return 4.0 }
        let words = lower.split(separator: " ")
        if t.trimmingCharacters(in: .whitespaces).hasSuffix(",") || (words.last.map { trailing.contains(String($0)) } ?? false) { return 2.6 }
        if command.firstMatch(in: lower, range: NSRange(lower.startIndex..., in: lower)) != nil { return 0.45 }
        if words.count > 2, let w = words.first, dictation.contains(String(w)) { return 2.0 }
        return 1.6
    }

    // cap: with no new words for this long, send anyway (music or a TV can
    // keep the sound level up). Longer when the words can't be the end.
    static func cap(_ t: String) -> TimeInterval { unfinished(t) ? 7 : 4 }
}

// Onset: a turn starts only after about 40 ms of sound clearly over the
// room's noise, so a single click or tap doesn't count as speech. Once
// someone is talking, a lower level keeps it going.
struct Onset {
    var floorDB: Float = -60
    var run = 0
    var talkingUntil: Double = 0

    // feed takes one buffer of samples and says whether it holds speech.
    mutating func feed(_ samples: UnsafePointer<Float>, count n: Int, rate: Double) -> Bool {
        let win = max(1, Int(rate / 100)) // 10 ms
        var speech = false
        let now = CFAbsoluteTimeGetCurrent()
        var i = 0
        while i < n {
            let m = min(win, n - i)
            var sum: Float = 0
            for k in 0..<m { let v = samples[i + k]; sum += v * v }
            let db = 10 * log10(max(sum / Float(m), 1e-10))
            floorDB = db < floorDB ? floorDB + (db - floorDB) * 0.3 : floorDB + 0.002
            let talking = now < talkingUntil
            let loud = db > max(floorDB + (talking ? 8 : 12), -55)
            run = loud ? run + 1 : 0
            if loud && (talking || run >= 4) {
                speech = true
                talkingUntil = now + 0.4
            }
            i += m
        }
        return speech
    }
}

// Permission help: a small panel beside System Settings with Owlbright
// Pilot's icon to drag into the list, and a reset button for when the
// switch is on but macOS doesn't see it.

final class DragTile: NSView, NSDraggingSource {
    let url = Bundle.main.bundleURL

    override func draw(_ dirtyRect: NSRect) {
        NSWorkspace.shared.icon(forFile: url.path).draw(in: bounds.insetBy(dx: 4, dy: 4))
    }

    override func mouseDown(with event: NSEvent) {
        let item = NSDraggingItem(pasteboardWriter: url as NSURL)
        item.setDraggingFrame(bounds, contents: NSWorkspace.shared.icon(forFile: url.path))
        beginDraggingSession(with: [item], event: event, source: self)
    }

    func draggingSession(_ session: NSDraggingSession, sourceOperationMaskFor context: NSDraggingContext) -> NSDragOperation { .copy }
}

final class PermHelp: NSObject {
    var panel: NSPanel?
    var timer: Timer?
    var pane = "accessibility"
    let label = NSTextField(wrappingLabelWithString: "")

    func granted() -> Bool { pane == "screen" ? CGPreflightScreenCaptureAccess() : AXIsProcessTrusted() }

    func show(pane: String) {
        self.pane = pane
        if panel == nil { build() }
        let what = pane == "screen" ? L("Screen & System Audio Recording") : L("the list")
        label.stringValue = L("Drag Owlbright Pilot into {what}, then turn its switch on.\nAlready on but not working? Reset and reopen.").replacingOccurrences(of: "{what}", with: what)
        place()
        panel?.orderFrontRegardless()
        timer?.invalidate()
        timer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in
            guard let self = self else { return }
            if self.granted() { self.hide(); emit("perm_granted", ["pane": self.pane]); return }
            self.place()
        }
    }

    func hide() {
        timer?.invalidate(); timer = nil
        panel?.orderOut(nil)
    }

    func build() {
        let p = NSPanel(contentRect: NSRect(x: 0, y: 0, width: 360, height: 96), styleMask: [.titled, .closable, .nonactivatingPanel, .utilityWindow], backing: .buffered, defer: false)
        p.title = "Owlbright Pilot"
        p.level = .floating
        p.isFloatingPanel = true
        p.hidesOnDeactivate = false
        let v = NSView(frame: p.contentView!.bounds)
        let tile = DragTile(frame: NSRect(x: 12, y: 16, width: 64, height: 64))
        tile.toolTip = L("Drag this into the list in System Settings")
        label.frame = NSRect(x: 88, y: 40, width: 260, height: 44)
        label.font = .systemFont(ofSize: 12)
        let reset = NSButton(title: L("Reset and reopen"), target: self, action: #selector(resetTapped))
        reset.bezelStyle = .rounded
        reset.frame = NSRect(x: 84, y: 8, width: 150, height: 28)
        v.addSubview(tile); v.addSubview(label); v.addSubview(reset)
        p.contentView = v
        panel = p
    }

    @objc func resetTapped() {
        hide()
        emit("perm_reset", ["pane": pane])
    }

    // place puts the panel just below the System Settings window, or at the
    // top right of the screen when that window isn't found.
    func place() {
        guard let p = panel, let screen = NSScreen.main else { return }
        var target = NSPoint(x: screen.visibleFrame.maxX - p.frame.width - 20, y: screen.visibleFrame.maxY - p.frame.height - 20)
        if let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] {
            for w in list where (w[kCGWindowOwnerName as String] as? String) == "System Settings" && ((w[kCGWindowLayer as String] as? Int) ?? 0) == 0 {
                if let bd = w[kCGWindowBounds as String] as? NSDictionary, let r = CGRect(dictionaryRepresentation: bd) {
                    // CG windows count down from the top of the main screen; AppKit up from the bottom.
                    let top = NSScreen.screens.first?.frame.maxY ?? screen.frame.maxY
                    target = NSPoint(x: r.minX, y: top - r.maxY - p.frame.height - 8)
                    if target.y < screen.visibleFrame.minY { target.y = top - r.maxY + 8 }
                }
                break
            }
        }
        p.setFrameOrigin(target)
    }
}


// --selftest checks the parts that don't need a screen or a microphone.
func runSelfTest() -> Never {
    var bad = 0
    func expect(_ ok: Bool, _ what: String) {
        print((ok ? "ok   " : "FAIL ") + what)
        if !ok { bad += 1 }
    }
    let sizes = Set(HelperText.table.values.map(\.count))
    expect(HelperText.table.count == 5 && sizes.count == 1, "bar text in five languages, same size")
    expect(HelperText.table["fr"]?["Allow"] == "Autoriser" && HelperText.table["de"]?["Skip"] == "Überspringen", "bar text lookups")
    let p = SpeechBoundary.pause
    expect(p("scroll down") < 0.6, "a complete short command ends fast")
    expect(p("click 3") < 0.6, "click with a number ends fast")
    expect(p("yes") == 0.7, "yes is quick")
    expect(p("click") >= 4, "a lone verb waits")
    expect(p("type \"hello") >= 4, "an open quote waits")
    expect(p("open Mail and") == 2.6, "a trailing and waits")
    expect(p("make a note with my shopping list") == 1.6, "a normal sentence keeps the default")
    expect(p("write an email to Sam about the trip") == 2.0, "dictation gets longer")
    expect(SpeechBoundary.cap("click") == 7, "unfinished words wait longer before sending anyway")
    expect(Secrets.matches("Verification code"), "verification code is secret")
    expect(Secrets.matches("Card number"), "card number is secret")
    expect(Secrets.matches("Enter PIN"), "PIN is secret")
    expect(!Secrets.matches("Search pins"), "pins is not a PIN")
    expect(!Secrets.matches("Subject"), "subject is not secret")
    let a = Thumb(px: [UInt8](repeating: 100, count: 160), cols: 16, rows: 10)
    var b = a; b.px[3] = 108
    expect(a.changed(b) == 0, "a small flicker is not a change")
    b.px[4] = 200
    expect(a.changed(b) == 1, "a real change counts")
    var o = Onset()
    var quiet = [Float](repeating: 0.0005, count: 4410)
    var click = quiet; for i in 0..<300 { click[i] = 0.5 }
    var voice = quiet; for i in 0..<2205 { voice[i] = 0.2 * sin(Float(i) / 3) }
    _ = quiet.withUnsafeBufferPointer { o.feed($0.baseAddress!, count: $0.count, rate: 44100) }
    expect(!click.withUnsafeBufferPointer { o.feed($0.baseAddress!, count: $0.count, rate: 44100) }, "a 7 ms click is not speech")
    expect(voice.withUnsafeBufferPointer { o.feed($0.baseAddress!, count: $0.count, rate: 44100) }, "50 ms of voice is speech")
    quiet[0] = 0
    print(bad == 0 ? "all passed" : "\(bad) failed")
    exit(bad == 0 ? 0 : 1)
}

// MARK: - Interface language

// The bar, approval card, menu and permission panel in the app's language,
// which Owlbright passes as --lang. Text Go sends (statuses, mode names) is
// looked up too; anything not in the table stays as it is.
enum HelperText {
    static let lang: String = {
        let a = CommandLine.arguments
        if let i = a.firstIndex(of: "--lang"), i + 1 < a.count { return a[i + 1] }
        return "en"
    }()
    static let table: [String: [String: String]] = [
        "fr": [
            "Starting the microphone…": "Démarrage du micro…",
            "Listening. Say something to change the plan, or \"stop\".": "J'écoute. Dites quelque chose pour changer le plan, ou « stop ».",
            "Listening… just say what to do.": "J'écoute… dites simplement quoi faire.",
            "Listen (⌥Space). Hold ⌥⇧Space to talk.": "Écouter (⌥Espace). Maintenez ⌥⇧Espace pour parler.",
            "Go": "Go",
            "Stop  esc": "Arrêter  esc",
            "Stop Pilot (Esc, or say “stop”)": "Arrêter Pilot (Esc, ou dites « stop »)",
            "Stop listening": "Arrêter l'écoute",
            "Listen": "Écouter",
            "Listening… say something to change the plan": "J'écoute… dites quelque chose pour changer le plan",
            "Add an instruction, or say it": "Ajoutez une consigne, ou dites-la",
            "Listening… just say what to do": "J'écoute… dites simplement quoi faire",
            "What should I do? Hold ⌥⇧Space to talk": "Que dois-je faire ? Maintenez ⌥⇧Espace pour parler",
            "Allow": "Autoriser",
            "Allow in this app": "Autoriser dans cette app",
            "Allow in {app}": "Autoriser dans {app}",
            "Don't ask again in this app until the task ends": "Ne plus demander dans cette app jusqu'à la fin de la tâche",
            "Allow all": "Tout autoriser",
            "Don't ask again until the task ends": "Ne plus demander jusqu'à la fin de la tâche",
            "Skip": "Passer",
            "Stop": "Arrêter",
            "Allow this step?": "Autoriser cette étape ?",
            "Return allows. Esc stops. Or say “yes” or “no”.": "Retour autorise. Esc arrête. Ou dites « oui » ou « non ».",
            "Drive": "Pilotage",
            "Background": "Arrière-plan",
            "Dry run": "Simulation",
            "Guide": "Guide",
            "Pilot's mode. Click to switch: Drive uses the mouse and keyboard, Background never moves the pointer, Dry run only shows what it would do, Guide only points.": "Mode de Pilot. Cliquez pour changer : Pilotage utilise la souris et le clavier, Arrière-plan ne bouge jamais le pointeur, Simulation montre seulement ce qu'il ferait, Guide se contente de montrer.",
            "Pilot needs you": "Pilot a besoin de vous",
            "Pilot Live is on": "Pilot Live est actif",
            "Pilot is working": "Pilot travaille",
            "Pilot is ready": "Pilot est prêt",
            "Open Pilot  (⌥Space)": "Ouvrir Pilot  (⌥Espace)",
            "Open Owlbright": "Ouvrir Owlbright",
            "Cleared. Say it again, or press Esc to close.": "Effacé. Répétez, ou appuyez sur Esc pour fermer.",
            "Screen & System Audio Recording": "Enregistrement de l'écran et de l'audio système",
            "the list": "la liste",
            "Drag Owlbright Pilot into {what}, then turn its switch on.\nAlready on but not working? Reset and reopen.": "Faites glisser Owlbright Pilot dans {what}, puis activez son interrupteur.\nDéjà activé mais ça ne marche pas ? Réinitialisez et rouvrez.",
            "Reset and reopen": "Réinitialiser et rouvrir",
            "Drag this into the list in System Settings": "Faites glisser ceci dans la liste des Réglages Système",
            "On “{label}”": "Sur « {label} »",
            "Skipping in {n} s unless you answer": "Ignoré dans {n} s sans réponse",
            "Live mode: talk while Pilot watches the screen and works (off)": "Mode Live : parlez pendant que Pilot regarde l'écran et travaille (désactivé)",
            "Live mode is on: your voice and screen go to the Live model. Click or press Esc to turn it off.": "Le mode Live est actif : votre voix et votre écran vont au modèle Live. Cliquez ou appuyez sur Esc pour l'arrêter.",
        ],
        "es": [
            "Starting the microphone…": "Iniciando el micrófono…",
            "Listening. Say something to change the plan, or \"stop\".": "Te escucho. Di algo para cambiar el plan, o \"para\".",
            "Listening… just say what to do.": "Te escucho… di qué hacer.",
            "Listen (⌥Space). Hold ⌥⇧Space to talk.": "Escuchar (⌥Espacio). Mantén ⌥⇧Espacio para hablar.",
            "Go": "Ir",
            "Stop  esc": "Detener  esc",
            "Stop Pilot (Esc, or say “stop”)": "Detener Pilot (Esc, o di “para”)",
            "Stop listening": "Dejar de escuchar",
            "Listen": "Escuchar",
            "Listening… say something to change the plan": "Te escucho… di algo para cambiar el plan",
            "Add an instruction, or say it": "Añade una instrucción, o dila",
            "Listening… just say what to do": "Te escucho… di qué hacer",
            "What should I do? Hold ⌥⇧Space to talk": "¿Qué hago? Mantén ⌥⇧Espacio para hablar",
            "Allow": "Permitir",
            "Allow in this app": "Permitir en esta app",
            "Allow in {app}": "Permitir en {app}",
            "Don't ask again in this app until the task ends": "No volver a preguntar en esta app hasta que acabe la tarea",
            "Allow all": "Permitir todo",
            "Don't ask again until the task ends": "No volver a preguntar hasta que acabe la tarea",
            "Skip": "Omitir",
            "Stop": "Detener",
            "Allow this step?": "¿Permitir este paso?",
            "Return allows. Esc stops. Or say “yes” or “no”.": "Retorno permite. Esc para. O di “sí” o “no”.",
            "Drive": "Control",
            "Background": "Segundo plano",
            "Dry run": "Simulación",
            "Guide": "Guía",
            "Pilot's mode. Click to switch: Drive uses the mouse and keyboard, Background never moves the pointer, Dry run only shows what it would do, Guide only points.": "Modo de Pilot. Haz clic para cambiar: Control usa el ratón y el teclado, Segundo plano nunca mueve el puntero, Simulación solo muestra lo que haría, Guía solo señala.",
            "Pilot needs you": "Pilot te necesita",
            "Pilot Live is on": "Pilot Live está activado",
            "Pilot is working": "Pilot está trabajando",
            "Pilot is ready": "Pilot está listo",
            "Open Pilot  (⌥Space)": "Abrir Pilot  (⌥Espacio)",
            "Open Owlbright": "Abrir Owlbright",
            "Cleared. Say it again, or press Esc to close.": "Borrado. Repítelo, o pulsa Esc para cerrar.",
            "Screen & System Audio Recording": "Grabación de pantalla y audio del sistema",
            "the list": "la lista",
            "Drag Owlbright Pilot into {what}, then turn its switch on.\nAlready on but not working? Reset and reopen.": "Arrastra Owlbright Pilot a {what} y activa su interruptor.\n¿Ya está activado pero no funciona? Restablece y vuelve a abrir.",
            "Reset and reopen": "Restablecer y reabrir",
            "Drag this into the list in System Settings": "Arrastra esto a la lista de Ajustes del Sistema",
            "On “{label}”": "En “{label}”",
            "Skipping in {n} s unless you answer": "Se salta en {n} s si no respondes",
            "Live mode: talk while Pilot watches the screen and works (off)": "Modo Live: habla mientras Pilot mira la pantalla y trabaja (desactivado)",
            "Live mode is on: your voice and screen go to the Live model. Click or press Esc to turn it off.": "El modo Live está activado: tu voz y tu pantalla van al modelo Live. Haz clic o pulsa Esc para desactivarlo.",
        ],
        "pt": [
            "Starting the microphone…": "Iniciando o microfone…",
            "Listening. Say something to change the plan, or \"stop\".": "Ouvindo. Diga algo para mudar o plano, ou \"pare\".",
            "Listening… just say what to do.": "Ouvindo… é só dizer o que fazer.",
            "Listen (⌥Space). Hold ⌥⇧Space to talk.": "Ouvir (⌥Espaço). Segure ⌥⇧Espaço para falar.",
            "Go": "Ir",
            "Stop  esc": "Parar  esc",
            "Stop Pilot (Esc, or say “stop”)": "Parar o Pilot (Esc, ou diga “pare”)",
            "Stop listening": "Parar de ouvir",
            "Listen": "Ouvir",
            "Listening… say something to change the plan": "Ouvindo… diga algo para mudar o plano",
            "Add an instruction, or say it": "Adicione uma instrução, ou diga",
            "Listening… just say what to do": "Ouvindo… é só dizer o que fazer",
            "What should I do? Hold ⌥⇧Space to talk": "O que devo fazer? Segure ⌥⇧Espaço para falar",
            "Allow": "Permitir",
            "Allow in this app": "Permitir neste app",
            "Allow in {app}": "Permitir no {app}",
            "Don't ask again in this app until the task ends": "Não perguntar de novo neste app até a tarefa terminar",
            "Allow all": "Permitir tudo",
            "Don't ask again until the task ends": "Não perguntar de novo até a tarefa terminar",
            "Skip": "Pular",
            "Stop": "Parar",
            "Allow this step?": "Permitir esta etapa?",
            "Return allows. Esc stops. Or say “yes” or “no”.": "Return permite. Esc para. Ou diga “sim” ou “não”.",
            "Drive": "Controle",
            "Background": "Segundo plano",
            "Dry run": "Simulação",
            "Guide": "Guia",
            "Pilot's mode. Click to switch: Drive uses the mouse and keyboard, Background never moves the pointer, Dry run only shows what it would do, Guide only points.": "Modo do Pilot. Clique para mudar: Controle usa o mouse e o teclado, Segundo plano nunca move o ponteiro, Simulação só mostra o que faria, Guia só aponta.",
            "Pilot needs you": "O Pilot precisa de você",
            "Pilot Live is on": "O Pilot Live está ativado",
            "Pilot is working": "O Pilot está trabalhando",
            "Pilot is ready": "O Pilot está pronto",
            "Open Pilot  (⌥Space)": "Abrir o Pilot  (⌥Espaço)",
            "Open Owlbright": "Abrir o Owlbright",
            "Cleared. Say it again, or press Esc to close.": "Apagado. Diga de novo, ou pressione Esc para fechar.",
            "Screen & System Audio Recording": "Gravação de Tela e Áudio do Sistema",
            "the list": "a lista",
            "Drag Owlbright Pilot into {what}, then turn its switch on.\nAlready on but not working? Reset and reopen.": "Arraste o Owlbright Pilot para {what} e ative a chave.\nJá está ativado mas não funciona? Redefina e reabra.",
            "Reset and reopen": "Redefinir e reabrir",
            "Drag this into the list in System Settings": "Arraste isto para a lista nos Ajustes do Sistema",
            "On “{label}”": "Em “{label}”",
            "Skipping in {n} s unless you answer": "Será pulado em {n} s se você não responder",
            "Live mode: talk while Pilot watches the screen and works (off)": "Modo Live: fale enquanto o Pilot olha a tela e trabalha (desativado)",
            "Live mode is on: your voice and screen go to the Live model. Click or press Esc to turn it off.": "O modo Live está ativado: sua voz e sua tela vão para o modelo Live. Clique ou pressione Esc para desativar.",
        ],
        "it": [
            "Starting the microphone…": "Avvio del microfono…",
            "Listening. Say something to change the plan, or \"stop\".": "Ti ascolto. Di' qualcosa per cambiare il piano, o \"basta\".",
            "Listening… just say what to do.": "Ti ascolto… di' cosa fare.",
            "Listen (⌥Space). Hold ⌥⇧Space to talk.": "Ascolta (⌥Spazio). Tieni premuto ⌥⇧Spazio per parlare.",
            "Go": "Vai",
            "Stop  esc": "Ferma  esc",
            "Stop Pilot (Esc, or say “stop”)": "Ferma Pilot (Esc, o di' “basta”)",
            "Stop listening": "Smetti di ascoltare",
            "Listen": "Ascolta",
            "Listening… say something to change the plan": "Ti ascolto… di' qualcosa per cambiare il piano",
            "Add an instruction, or say it": "Aggiungi un'istruzione, o dilla",
            "Listening… just say what to do": "Ti ascolto… di' cosa fare",
            "What should I do? Hold ⌥⇧Space to talk": "Cosa devo fare? Tieni premuto ⌥⇧Spazio per parlare",
            "Allow": "Consenti",
            "Allow in this app": "Consenti in questa app",
            "Allow in {app}": "Consenti in {app}",
            "Don't ask again in this app until the task ends": "Non chiedere più in questa app fino alla fine dell'attività",
            "Allow all": "Consenti tutto",
            "Don't ask again until the task ends": "Non chiedere più fino alla fine dell'attività",
            "Skip": "Salta",
            "Stop": "Ferma",
            "Allow this step?": "Consentire questo passaggio?",
            "Return allows. Esc stops. Or say “yes” or “no”.": "Invio consente. Esc ferma. Oppure di' “sì” o “no”.",
            "Drive": "Guida",
            "Background": "In background",
            "Dry run": "Simulazione",
            "Guide": "Indica",
            "Pilot's mode. Click to switch: Drive uses the mouse and keyboard, Background never moves the pointer, Dry run only shows what it would do, Guide only points.": "Modalità di Pilot. Fai clic per cambiare: Guida usa mouse e tastiera, In background non muove mai il puntatore, Simulazione mostra solo cosa farebbe, Indica si limita a indicare.",
            "Pilot needs you": "Pilot ha bisogno di te",
            "Pilot Live is on": "Pilot Live è attivo",
            "Pilot is working": "Pilot sta lavorando",
            "Pilot is ready": "Pilot è pronto",
            "Open Pilot  (⌥Space)": "Apri Pilot  (⌥Spazio)",
            "Open Owlbright": "Apri Owlbright",
            "Cleared. Say it again, or press Esc to close.": "Cancellato. Ripetilo, o premi Esc per chiudere.",
            "Screen & System Audio Recording": "Registrazione schermo e audio di sistema",
            "the list": "l'elenco",
            "Drag Owlbright Pilot into {what}, then turn its switch on.\nAlready on but not working? Reset and reopen.": "Trascina Owlbright Pilot in {what}, poi attiva il suo interruttore.\nGià attivo ma non funziona? Reimposta e riapri.",
            "Reset and reopen": "Reimposta e riapri",
            "Drag this into the list in System Settings": "Trascina questo nell'elenco di Impostazioni di Sistema",
            "On “{label}”": "Su “{label}”",
            "Skipping in {n} s unless you answer": "Salto tra {n} s se non rispondi",
            "Live mode: talk while Pilot watches the screen and works (off)": "Modalità Live: parla mentre Pilot guarda lo schermo e lavora (disattivata)",
            "Live mode is on: your voice and screen go to the Live model. Click or press Esc to turn it off.": "La modalità Live è attiva: la tua voce e lo schermo vanno al modello Live. Fai clic o premi Esc per disattivarla.",
        ],
        "de": [
            "Starting the microphone…": "Mikrofon wird gestartet…",
            "Listening. Say something to change the plan, or \"stop\".": "Ich höre zu. Sag etwas, um den Plan zu ändern, oder \"stopp\".",
            "Listening… just say what to do.": "Ich höre zu… sag einfach, was zu tun ist.",
            "Listen (⌥Space). Hold ⌥⇧Space to talk.": "Zuhören (⌥Leertaste). Halte ⌥⇧Leertaste zum Sprechen.",
            "Go": "Los",
            "Stop  esc": "Stopp  esc",
            "Stop Pilot (Esc, or say “stop”)": "Pilot stoppen (Esc, oder sag „stopp“)",
            "Stop listening": "Zuhören beenden",
            "Listen": "Zuhören",
            "Listening… say something to change the plan": "Ich höre zu… sag etwas, um den Plan zu ändern",
            "Add an instruction, or say it": "Füge eine Anweisung hinzu, oder sag sie",
            "Listening… just say what to do": "Ich höre zu… sag einfach, was zu tun ist",
            "What should I do? Hold ⌥⇧Space to talk": "Was soll ich tun? Halte ⌥⇧Leertaste zum Sprechen",
            "Allow": "Erlauben",
            "Allow in this app": "In dieser App erlauben",
            "Allow in {app}": "In {app} erlauben",
            "Don't ask again in this app until the task ends": "In dieser App bis zum Ende der Aufgabe nicht mehr fragen",
            "Allow all": "Alles erlauben",
            "Don't ask again until the task ends": "Bis zum Ende der Aufgabe nicht mehr fragen",
            "Skip": "Überspringen",
            "Stop": "Stoppen",
            "Allow this step?": "Diesen Schritt erlauben?",
            "Return allows. Esc stops. Or say “yes” or “no”.": "Return erlaubt. Esc stoppt. Oder sag „ja“ oder „nein“.",
            "Drive": "Steuern",
            "Background": "Hintergrund",
            "Dry run": "Probelauf",
            "Guide": "Zeigen",
            "Pilot's mode. Click to switch: Drive uses the mouse and keyboard, Background never moves the pointer, Dry run only shows what it would do, Guide only points.": "Pilot-Modus. Klicken zum Wechseln: Steuern nutzt Maus und Tastatur, Hintergrund bewegt nie den Zeiger, Probelauf zeigt nur, was passieren würde, Zeigen zeigt nur.",
            "Pilot needs you": "Pilot braucht dich",
            "Pilot Live is on": "Pilot Live ist an",
            "Pilot is working": "Pilot arbeitet",
            "Pilot is ready": "Pilot ist bereit",
            "Open Pilot  (⌥Space)": "Pilot öffnen  (⌥Leertaste)",
            "Open Owlbright": "Owlbright öffnen",
            "Cleared. Say it again, or press Esc to close.": "Gelöscht. Sag es noch einmal oder drück Esc zum Schließen.",
            "Screen & System Audio Recording": "Bildschirm- & Systemaudioaufnahme",
            "the list": "die Liste",
            "Drag Owlbright Pilot into {what}, then turn its switch on.\nAlready on but not working? Reset and reopen.": "Zieh Owlbright Pilot in {what} und schalte ihn ein.\nSchon an, aber es geht nicht? Zurücksetzen und neu öffnen.",
            "Reset and reopen": "Zurücksetzen und neu öffnen",
            "Drag this into the list in System Settings": "Zieh das in die Liste in den Systemeinstellungen",
            "On “{label}”": "Auf „{label}“",
            "Skipping in {n} s unless you answer": "Wird in {n} s übersprungen, wenn du nicht antwortest",
            "Live mode: talk while Pilot watches the screen and works (off)": "Live-Modus: sprich, während Pilot den Bildschirm sieht und arbeitet (aus)",
            "Live mode is on: your voice and screen go to the Live model. Click or press Esc to turn it off.": "Der Live-Modus ist an: Stimme und Bildschirm gehen an das Live-Modell. Klick oder drück Esc zum Ausschalten.",
        ],
    ]
}

func L(_ s: String) -> String { HelperText.table[HelperText.lang]?[s] ?? s }
