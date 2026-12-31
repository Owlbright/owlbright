package main

// Test set tasks for web pages and common apps. The web tasks use small
// local pages in the test folder, so no account is involved; each page
// reports what happened in its title, which the check reads.

const labHead = `<!doctype html><meta charset="utf-8"><title>waiting</title><style>body{font:18px -apple-system;padding:40px}button,input{font:18px -apple-system;padding:8px}</style>`

func chromeTitle(want string) evalCheck {
	return evalCheck{Kind: "script", Arg: `tell application "Google Chrome" to return title of active tab of front window`, Want: want}
}

func chromeOpen(file string) []string {
	return []string{`tell application "Google Chrome"
activate
open location "file://{dir}/` + file + `"
end tell
delay 1`}
}

// excelNewBook gives the Excel tasks their own blank workbook in front, so
// Pilot never starts on one of the user's (an early version wrote into a
// user's workbook twice when that was in front). It prints the name for cleanup.
var excelNewBook = []string{`tell application "Microsoft Excel"
activate
set w to make new workbook
return "` + evalBookTag + `" & (name of w)
end tell`}

const evalBookTag = "OWLBOOK:"

func webEvalTasks() []PilotEvalTask {
	d := "the Owlbright Test folder in the home folder"
	return []PilotEvalTask{
		// A form field whose page keeps its own copy of the value (as React does).
		// Like a real form it says on the page whether it was sent: with only
		// the title changing, a model couldn't tell it had worked and kept
		// clicking Submit.
		{ID: "web-form", Name: "Fill a web form", needs: "Google Chrome",
			Task:  "On the page open in Chrome, type Ada Lovelace in the Name field and press Submit",
			files: map[string]string{"form.html": labHead + `<label>Name <input id=n aria-label="Name"></label> <button id=b>Submit</button><p id=ok></p><script>let v="";n.addEventListener("input",e=>v=e.target.value);b.onclick=()=>{document.title="name:"+v;ok.textContent=v?"Thanks, "+v+". Your form was sent.":"Please enter a name."}</script>`},
			setup: chromeOpen("form.html"), check: chromeTitle("name:Ada Lovelace")},
		{ID: "web-suggest", Name: "Pick a suggestion", needs: "Google Chrome",
			Task:  "On the page open in Chrome, type man in the Fruit box and pick Mango from the suggestions",
			files: map[string]string{"suggest.html": labHead + `<label>Fruit <input id=f aria-label="Fruit" autocomplete=off></label><div id=s role=listbox></div><script>const all=["Mandarin","Mango","Apple","Melon"];f.addEventListener("input",()=>{s.innerHTML="";all.filter(x=>x.toLowerCase().startsWith(f.value.toLowerCase())&&f.value).forEach(x=>{const o=document.createElement("div");o.setAttribute("role","option");o.textContent=x;o.style.cssText="padding:6px;cursor:pointer";o.onclick=()=>{f.value=x;s.innerHTML="";document.title="fruit:"+x};s.appendChild(o)})})</script>`},
			setup: chromeOpen("suggest.html"), check: chromeTitle("fruit:Mango")},
		{ID: "web-drag", Name: "Drag and drop", needs: "Google Chrome",
			Task:  "On the page open in Chrome, drag the card into the Done box",
			files: map[string]string{"drag.html": labHead + `<div id=c draggable=true style="width:140px;padding:20px;background:#5a4ba6;color:#fff">Card</div><div id=z style="margin-top:60px;width:300px;height:160px;border:3px dashed #888;padding:10px">Done</div><script>c.ondragstart=e=>e.dataTransfer.setData("text","c");z.ondragover=e=>e.preventDefault();z.ondrop=e=>{e.preventDefault();z.appendChild(c);document.title="dropped"}</script>`},
			setup: chromeOpen("drag.html"), check: chromeTitle("dropped")},
		{ID: "web-hover", Name: "Use a hover menu", needs: "Google Chrome",
			Task:  "On the page open in Chrome, open the Menu by hovering over it and click Settings",
			files: map[string]string{"hover.html": labHead + `<style>#m .items{display:none}#m:hover .items{display:block}</style><div id=m style="width:160px"><div style="padding:10px;background:#eee">Menu</div><div class=items><button onclick="document.title='hovered'">Settings</button></div></div>`},
			setup: chromeOpen("hover.html"), check: chromeTitle("hovered")},
		{ID: "web-paste", Name: "Paste a table into a web grid", needs: "Google Chrome",
			Task:  "On the page open in Chrome, put this table into the grid: Item, Cost; Milk, 3; Bread, 4",
			files: map[string]string{"grid.html": labHead + `<p>Grid (click it, then paste):</p><div id=g contenteditable=true aria-label="Grid" style="min-height:120px;border:1px solid #888;padding:8px"></div><script>g.addEventListener("paste",e=>{e.preventDefault();const t=e.clipboardData.getData("text/plain").trim();const rows=t.split("\n").map(r=>r.split("\t"));g.textContent=JSON.stringify(rows);document.title="pasted:"+rows.length+"x"+rows[0].length})</script>`},
			setup: chromeOpen("grid.html"), check: chromeTitle("pasted:3x2")},
		{ID: "excel-table", Name: "Make an Excel sheet", needs: "Microsoft Excel", setup: excelNewBook,
			Task:  "In Microsoft Excel, make a new workbook with columns Item and Cost, rows Milk 3, Bread 4 and Eggs 5, and a total, then save it as grocery in " + d,
			check: evalCheck{Kind: "file", Arg: "grocery.xlsx"}},
		{ID: "excel-format", Name: "Format Excel cells", needs: "Microsoft Excel", setup: excelNewBook,
			Task:  "In Microsoft Excel, make a new workbook, put Budget in A1, make it bold with a dark blue fill and white text, then save it as styled in " + d,
			check: evalCheck{Kind: "script", Arg: `tell application "Microsoft Excel" to return bold of font object of range "A1" of sheet 1 of workbook "styled.xlsx"`, Want: "true"}},
		{ID: "dialog-quit", Name: "Handle a save dialog",
			Task: "Quit TextEdit without saving anything",
			// Quitting without saving throws away every unsaved document,
			// so only run when the only unsaved ones are the test's own.
			ready: `if application "TextEdit" is running then
tell application "TextEdit"
repeat with d in documents
if modified of d and (text of d does not contain "` + evalPrefix + `") then return 0
end repeat
end tell
end if
return 1`, why: "TextEdit has unsaved documents of yours; quitting without saving would lose them",
			setup: []string{`tell application "TextEdit"
activate
make new document with properties {text:"` + evalPrefix + ` unsaved"}
end tell
delay 0.5`},
			check: evalCheck{Kind: "notapp", Arg: "TextEdit"}},
	}
}
