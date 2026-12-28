//! Projects: a board of tasks, and the panel beside a task's discussion.

use leptos::ev;
use leptos::html;
use leptos::prelude::*;
use leptos::task::spawn_local;

use crate::agents::{field, input, select};
use crate::api::{self, Conversation, Project, Task, User};
use crate::dialogs::{close, show_err, Dialog, ErrorLine, Modal};
use crate::state::AppState;
use crate::Avatar;

const STATUSES: [(&str, &str); 5] = [("todo", "To do"), ("doing", "Doing"), ("blocked", "Blocked"), ("done", "Done"), ("dropped", "Dropped")];
const PRIORITIES: [(&str, &str); 3] = [("high", "High"), ("normal", "Normal"), ("low", "Low")];

fn label(list: &[(&str, &'static str)], value: &str) -> &'static str {
    list.iter().find(|x| x.0 == value).map_or("", |x| x.1)
}

fn options(list: &[(&str, &str)]) -> Vec<(String, String)> {
    list.iter().map(|x| (x.0.into(), x.1.into())).collect()
}

/// What a new task starts with.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Draft {
    project: i64,
    title: String,
    body: String,
    message: i64,
}

/// A task from a message: its first line is the title.
pub fn from_message(state: AppState, conv: i64, id: i64) -> Option<Draft> {
    let ws = state.convs.with_untracked(|cs| cs.iter().find(|c| c.id == conv).and_then(|c| c.workspace_id));
    let project = state.projects.with_untracked(|ps| {
        let open = || ps.iter().filter(|p| !p.archived);
        open().find(|p| Some(p.workspace_id) == ws).or_else(|| open().next()).map(|p| p.id)
    })?;
    let text = state.messages.with_untracked(|m| m.get(&conv)?.iter().find(|m| m.id == Some(id)).map(|m| m.body.clone()))?;
    let (first, rest) = text.split_once('\n').unwrap_or((&text, ""));
    let short: String = first.chars().take(100).collect();
    let body = if short.len() < first.len() { text.clone() } else { rest.trim().into() };
    Some(Draft { project, title: short, body, message: id })
}

/// Whether a workspace has projects to show.
pub fn any(state: AppState, ws: i64) -> bool {
    state.projects.with(|ps| ps.iter().any(|p| p.workspace_id == ws && !p.archived))
}

fn by_id(state: AppState, id: i64) -> Option<Project> {
    state.projects.with(|ps| ps.iter().find(|p| p.id == id).cloned())
}

/// The project of a task's discussion.
pub fn project(state: AppState, c: &Conversation) -> Option<Project> {
    by_id(state, state.project_of(c.name.as_deref()?, c.workspace_id)?)
}

/// Who can be given a project's tasks.
pub fn people(state: AppState, p: Option<Project>) -> Vec<User> {
    let Some(p) = p else { return vec![] };
    let mut list = state.people.with(|x| if x.0 == p.workspace_id { x.1.clone() } else { vec![] });
    list.extend(p.bots);
    list
}

fn assignees(state: AppState, p: Option<Project>) -> Vec<(String, String)> {
    let names = people(state, p).into_iter().map(|u| (u.username, if u.bot { format!("{} (agent)", u.display_name) } else { u.display_name }));
    std::iter::once((String::new(), "Nobody".to_string())).chain(names).collect()
}

/// Turns refs like WEM-12 into links to the task, for projects that exist.
pub fn link_refs(state: AppState, text: &str, out: &mut Vec<AnyView>) {
    let mut from = 0; // what's before is in `out`
    let mut start = 0;
    let part = |c: char| c.is_ascii_alphanumeric() || c == '-' || c == '_';
    for word in text.split_inclusive(|c| !part(c)) {
        let r = word.trim_end_matches(|c| !part(c));
        let number = r.split_once('-').filter(|(k, _)| k.len() > 1 && k.chars().all(|c| c.is_ascii_uppercase() || c.is_ascii_digit()))
            .and_then(|(_, n)| n.parse::<i64>().ok());
        if let Some(number) = number {
            out.push(text[from..start].to_string().into_any());
            from = start + r.len();
            let r = r.to_string();
            let ws = state.selected.get_untracked()
                .and_then(|s| state.convs.with_untracked(|cs| cs.iter().find(|c| c.id == s).and_then(|c| c.workspace_id)));
            out.push((move || match state.project_of(&r, ws) {
                Some(p) => view! { <button class="ref" on:click=move |_| state.open_task(p, number)>{r.clone()}</button> }.into_any(),
                None => r.clone().into_any(),
            }).into_any());
        }
        start += word.len();
    }
    out.push(text[from..].to_string().into_any());
}

/// Unread messages in a project's tasks, or in one task.
fn unread(state: AppState, project: &Project, task: Option<i64>) -> u32 {
    let (ws, prefix) = (Some(project.workspace_id), format!("{}-", project.key));
    state.unread.with(|u| state.convs.with(|cs| {
        cs.iter().filter(|c| match task {
            Some(id) => c.id == id,
            None => c.is_task() && c.workspace_id == ws && c.name.as_ref().is_some_and(|n| n.starts_with(&prefix)),
        }).filter_map(|c| u.get(&c.id)).sum()
    }))
}

fn badge(n: u32) -> Option<impl IntoView> {
    (n > 0).then(|| view! { <span class="badge">{n}</span> })
}

/// A workspace's projects in the sidebar.
#[component]
pub fn Section(ws: i64) -> impl IntoView {
    let state = expect_context::<AppState>();
    view! {
        <div class="section projects" hidden=move || !any(state, ws)>
            <span class="grow">"Projects"</span>
            <button class="icon i-plus" title="New project" on:click=move |_| state.dialog.set(Some(Dialog::Project(ws, None)))></button>
        </div>
        <For each=move || state.projects.with(|ps| ps.iter().filter(|p| p.workspace_id == ws && !p.archived).cloned().collect::<Vec<_>>())
            key=|p| (p.id, p.name.clone()) let:p>
            {
                let (id, name) = (p.id, p.name.clone());
                let count = Memo::new(move |_| unread(state, &p, None));
                view! {
                    <button class="conv channel" class:active=move || state.board.get() == Some(id)
                        class:unread=move || { count.get() > 0 } on:click=move |_| state.open_board(id)>
                        <span class="hash i-board"></span>
                        <span class="name">{name}</span>
                        {move || badge(count.get())}
                    </button>
                }
            }
        </For>
    }
}

#[component]
pub fn Board(id: i64) -> impl IntoView {
    let state = expect_context::<AppState>();
    let mine = RwSignal::new(false);
    let dragged = RwSignal::new(None::<i64>);
    let over = RwSignal::new("");
    let me = state.me();
    let project = Memo::new(move |_| by_id(state, id));
    let tasks = move |status: &'static str| state.tasks.with(|t| {
        t.get(&id).map(|l| l.iter().filter(|t| (t.status == status || status == "done" && t.status == "dropped")
            && (!mine.get() || t.assignee.as_ref().is_some_and(|u| u.id == me))).cloned().collect::<Vec<_>>()).unwrap_or_default()
    });
    let drop_on = move |status: &'static str| {
        over.set("");
        let Some(t) = dragged.get_untracked() else { return };
        dragged.set(None);
        let task = state.tasks.with_untracked(|all| all.get(&id).and_then(|l| l.iter().find(|x| x.id == t)).cloned());
        if let Some(t) = task.filter(|t| t.status != status) {
            set_status(state, t, status.into());
        }
    };
    let new_task = move |_| state.dialog.set(Some(Dialog::NewTask(Draft { project: id, ..Default::default() })));
    view! {
        <section class="conversation board">
            <header>
                <button class="icon back i-back" title="Back" on:click=move |_| state.board.set(None)></button>
                <div class="grow">
                    <div class="name">{move || project.get().map(|p| p.name)}</div>
                    <div class="muted small">{move || project.get().map(|p| p.key)}</div>
                </div>
                <label class="check"><input type="checkbox" prop:checked=mine on:change=move |_| mine.update(|m| *m = !*m)/><span>"Mine"</span></label>
                <button class="icon i-edit" title="Project settings" on:click=move |_| {
                    state.dialog.set(project.get_untracked().map(|p| Dialog::Project(p.workspace_id, Some(p))))
                }></button>
                <button class="primary" on:click=new_task>"New task"</button>
            </header>
            <div class="columns">
                {STATUSES[..4].iter().map(|&(status, name)| {
                    let list = Memo::new(move |_| tasks(status));
                    view! {
                        <div class="column" class:over=move || over.get() == status
                            on:dragover=move |e: ev::DragEvent| if dragged.get_untracked().is_some() { e.prevent_default(); over.set(status) }
                            on:drop=move |e: ev::DragEvent| { e.prevent_default(); drop_on(status) }>
                            <h2>{name}" "<span class="muted">{move || list.with(Vec::len)}</span></h2>
                            <For each=move || list.get() key=|t| (t.id, t.updated_at.clone(), t.status.clone()) let:t>
                                <Card t dragged/>
                            </For>
                        </div>
                    }.into_any()
                }).collect_view()}
            </div>
        </section>
    }
}

#[component]
fn Card(t: Task, dragged: RwSignal<Option<i64>>) -> impl IntoView {
    let state = expect_context::<AppState>();
    let (id, project, number, conv) = (t.id, t.project_id, t.number, t.conversation_id);
    let key = t.key.clone();
    let tag = if t.status == "dropped" { "Dropped" } else if t.priority == "normal" || t.closed_at.is_some() { "" } else { label(&PRIORITIES, &t.priority) };
    let count = move || by_id(state, project).map_or(0, |p| unread(state, &p, Some(conv)));
    view! {
        <button class="card" class:closed=t.closed_at.is_some() draggable="true" on:click=move |_| state.open_task(project, number)
            on:dragstart=move |e: ev::DragEvent| {
                if let Some(d) = e.data_transfer() { let _ = d.set_data("text/plain", &key); }
                dragged.set(Some(id));
            }
            on:dragend=move |_| dragged.set(None)>
            <span class="title">{t.title}</span>
            <span class="card-foot">
                <span class="muted">{t.key.clone()}</span>
                {(!tag.is_empty()).then(|| view! { <span class="pill" class:high=tag == "High">{tag}</span> })}
                {move || badge(count())}
                {t.assignee.map(|u| view! { <span class="who" title=u.display_name.clone()><Avatar user=u.clone() small=true/></span> })}
            </span>
        </button>
    }
}

fn set_status(state: AppState, mut t: Task, status: String) {
    t.closed_at = (status == "done" || status == "dropped").then(|| t.closed_at.unwrap_or_else(crate::state::now_iso));
    t.status = status.clone();
    state.save_task(t, serde_json::json!({ "status": status }));
}

/// "moved it from To do to Doing", for the history.
fn describe(change: &std::collections::BTreeMap<String, (Option<String>, Option<String>)>) -> String {
    let parts: Vec<String> = change.iter().map(|(field, (_, new))| {
        let new = new.as_deref().unwrap_or_default();
        match field.as_str() {
            "status" => format!("moved it to {}", label(&STATUSES, new)),
            "priority" => format!("set the priority to {}", label(&PRIORITIES, new)),
            "assignee" if new.is_empty() => "unassigned it".into(),
            "assignee" => format!("gave it to @{new}"),
            "title" => format!("renamed it to \u{201c}{new}\u{201d}"),
            _ => "changed the description".into(),
        }
    }).collect();
    parts.join(", ")
}

/// A task's details, beside its discussion.
#[component]
pub fn TaskPanel(conv: i64) -> impl IntoView {
    let state = expect_context::<AppState>();
    let history = RwSignal::new(Vec::<api::TaskEvent>::new());
    let editing = RwSignal::new(false);
    let about = Memo::new(move |_| state.convs.with(|cs| cs.iter().find(|c| c.id == conv).map(|c| (c.name.clone(), c.workspace_id))));
    let project = Memo::new(move |_| {
        let (name, ws) = about.get()?;
        by_id(state, state.project_of(&name?, ws)?)
    });
    // Opened from a notification or after a reload, its board may not be loaded yet.
    Effect::new(move |_| if let Some(p) = project.get() {
        state.board.set(Some(p.id));
        state.load_tasks(p.id);
    });
    let task = Memo::new(move |_| state.tasks.with(|all| all.get(&project.get()?.id)?.iter().find(|t| t.conversation_id == conv).cloned()));
    let number = move || about.get()?.0?.split_once('-')?.1.parse::<i64>().ok();
    // The history changes with the task. An old closed task isn't on the board, so this also adds it.
    Effect::new(move |_| {
        let loaded = state.tasks.with(|all| project.get().is_some_and(|p| all.contains_key(&p.id)));
        let _ = task.with(|t| t.as_ref().map(|t| t.updated_at.clone()));
        let (true, Some(token), Some(p), Some(n)) = (loaded, state.token(), project.get_untracked(), untrack(number)) else { return };
        spawn_local(async move {
            if let Ok(d) = api::task(&token, p.id, n).await {
                history.try_set(d.history);
                if task.try_get_untracked().flatten().is_none() {
                    state.upsert_task(d.task);
                }
            }
        });
    });
    let form = NodeRef::<html::Form>::new();
    let save = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let (Some(mut t), Some(f)) = (task.get_untracked(), form.get_untracked()) else { return };
        let Ok(data) = web_sys::FormData::new_with_form(&f) else { return };
        t.title = data.get("title").as_string().unwrap_or_default().trim().into();
        t.body = data.get("body").as_string().unwrap_or_default().trim().replace("\r\n", "\n");
        if t.title.is_empty() {
            return;
        }
        let body = serde_json::json!({ "title": t.title, "body": t.body });
        editing.set(false);
        state.save_task(t, body);
    };
    view! {
        <aside class="task-panel">
            {move || if editing.get() {
                // Not updated while it's open, so a change by someone else doesn't clear it.
                task.get_untracked().map(|t| view! {
                    <form class="stack" node_ref=form on:submit=save>
                        {input("title", "200", "Title".into(), t.title)}
                        <textarea name="body" rows="8" maxlength="20000" placeholder="Description">{t.body}</textarea>
                        <div class="actions">
                            <button class="primary">"Save"</button>
                            <button type="button" class="link" on:click=move |_| editing.set(false)>"Cancel"</button>
                        </div>
                    </form>
                }).into_any()
            } else {
                task.get().map(|t| view! {
                    <div class="task-title">
                        <h2>{t.title}</h2>
                        <button class="icon i-edit" title="Edit task" on:click=move |_| editing.set(true)></button>
                    </div>
                    {(!t.body.is_empty()).then(|| view! { <div class="text">{crate::linkify(state, &t.body)}</div> })}
                }).into_any()
            }}
            {move || task.get().map(|t| {
                let (a, b) = (t.clone(), t.clone());
                let who = t.assignee.as_ref().map(|u| u.username.clone()).unwrap_or_default();
                let mut list = assignees(state, project.get());
                // Someone who left still shows on a closed task.
                if let Some(u) = t.assignee.as_ref().filter(|u| !list.iter().any(|x| x.0 == u.username)) {
                    list.push((u.username.clone(), u.display_name.clone()));
                }
                let source = t.source.clone().filter(|s| state.convs.with_untracked(|cs| cs.iter().any(|c| c.id == s.conversation_id)));
                view! {
                    <div class="task-fields">
                        {field("Status", select("status", options(&STATUSES), t.status.clone(), move |v| set_status(state, a.clone(), v)))}
                        {field("Assigned to", select("assignee", list, who, move |v| {
                            let mut t = b.clone();
                            t.assignee = people(state, project.get_untracked()).into_iter().find(|u| u.username == v);
                            state.save_task(t, serde_json::json!({ "assignee": v }));
                        }))}
                        {field("Priority", select("priority", options(&PRIORITIES), t.priority.clone(), {
                            let t = t.clone();
                            move |v| {
                                let mut t = t.clone();
                                t.priority = v.clone();
                                state.save_task(t, serde_json::json!({ "priority": v }));
                            }
                        }))}
                    </div>
                    {source.map(|s| view! {
                        <button class="link left" on:click=move |_| { state.select(s.conversation_id); state.jump_to(s.conversation_id, s.message_id) }>"Go to the message it came from"</button>
                    })}
                }
            })}
            <details class="removed">
                <summary>"History"</summary>
                {move || task.get().map(|t| view! { <p class="muted small">{format!("{} · {} created it", day(&t.created_at), t.created_by.display_name)}</p> })}
                {move || history.get().into_iter().map(|h| {
                    view! { <p class="muted small">{format!("{} · {} {}", day(&h.created_at), h.actor.display_name, describe(&h.change))}</p> }
                }).collect_view()}
            </details>
        </aside>
    }
}

fn day(iso: &str) -> String {
    let d = String::from(js_sys::Date::new(&iso.into()).to_date_string()); // Sun Dec 27 2026
    format!("{} {}", d.get(4..10).unwrap_or_default(), crate::time_hm(iso))
}

#[component]
pub fn NewTask(draft: Draft) -> impl IntoView {
    let state = expect_context::<AppState>();
    let err = RwSignal::new(None::<String>);
    let busy = RwSignal::new(false);
    let project = RwSignal::new(draft.project);
    let who = RwSignal::new(String::new()); // kept when the list of people loads
    let form = NodeRef::<html::Form>::new();
    Effect::new(move |_| if let Some(p) = by_id(state, project.get()) { state.load_people(p.workspace_id) });
    Effect::new(move |_| if let Some(i) = form.get().and_then(|f| f.query_selector("input").ok().flatten()) {
        use wasm_bindgen::JsCast;
        let _ = i.unchecked_into::<web_sys::HtmlElement>().focus();
    });
    let choices = state.projects.with_untracked(|ps| ps.iter().filter(|p| !p.archived).map(|p| (p.id.to_string(), p.name.clone())).collect::<Vec<_>>());
    let message = draft.message;
    let submit = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let (Some(token), Some(f)) = (state.token(), form.get_untracked()) else { return };
        let Ok(data) = web_sys::FormData::new_with_form(&f) else { return };
        let text = |name: &str| data.get(name).as_string().unwrap_or_default();
        let body = serde_json::json!({ "title": text("title"), "body": text("body").replace("\r\n", "\n"), "priority": text("priority"),
            "assignee": text("assignee"), "message_id": message });
        let id = project.get_untracked();
        busy.set(true);
        err.set(None);
        spawn_local(async move {
            match api::save_task(&token, id, None, &body).await {
                Ok(t) => {
                    let number = t.number;
                    state.upsert_task(t);
                    // Made from a message: show it. On the board, it's there already.
                    if message > 0 { state.open_task(id, number) } else { close(state) }
                }
                Err(e) => {
                    show_err(state, err, e);
                    busy.set(false);
                }
            }
        });
    };
    view! {
        <Modal title="New task">
            <form class="stack" node_ref=form on:submit=submit autocomplete="off">
                {field("Title", input("title", "200", "What done looks like".into(), draft.title))}
                {field("Description (optional)", view! { <textarea name="body" rows="4" maxlength="20000">{draft.body}</textarea> }.into_any())}
                {(choices.len() > 1).then(|| field("Project", select("project", choices, draft.project.to_string(), move |v| project.set(v.parse().unwrap_or(0)))))}
                <div class="pair">
                    {move || field("Assign to", select("assignee", assignees(state, by_id(state, project.get())), who.get_untracked(), move |v| who.set(v)))}
                    {field("Priority", select("priority", options(&PRIORITIES), "normal".into(), |_| ()))}
                </div>
                <p class="muted small">"An AI agent starts as soon as you give it a task."</p>
                <ErrorLine err/>
                <button class="primary" disabled=busy>"Create task"</button>
            </form>
        </Modal>
    }
}

/// "WeMail" -> "WEM", "Status Labs" -> "SL".
fn suggest_key(name: &str) -> String {
    let words: Vec<&str> = name.split_whitespace().collect();
    let letters: String = match words.as_slice() {
        [one] => one.chars().take(3).collect(),
        many => many.iter().filter_map(|w| w.chars().next()).collect(),
    };
    letters.chars().filter(char::is_ascii_alphanumeric).take(10).collect::<String>().to_uppercase()
}

#[component]
pub fn ProjectForm(ws: i64, project: Option<Project>) -> impl IntoView {
    let state = expect_context::<AppState>();
    let err = RwSignal::new(None::<String>);
    let busy = RwSignal::new(false);
    let sure = RwSignal::new(false);
    let agents = RwSignal::new(Vec::<User>::new());
    let id = project.as_ref().map(|p| p.id);
    let name = RwSignal::new(project.as_ref().map(|p| p.name.clone()).unwrap_or_default());
    let key = RwSignal::new(None::<String>);
    let has: Vec<i64> = project.as_ref().map(|p| p.bots.iter().map(|b| b.id).collect()).unwrap_or_default();
    // Bots that aren't AI agents are added through the API; keep them.
    let others = StoredValue::new(has.clone());
    let form = NodeRef::<html::Form>::new();
    spawn_local(async move {
        let Some(token) = state.token() else { return };
        if let Ok(a) = api::agents(&token, ws).await {
            others.try_update_value(|o| o.retain(|b| !a.agents.iter().any(|a| a.id == *b)));
            agents.try_set(a.agents.into_iter().map(|a| User { id: a.id, username: a.username, display_name: a.display_name, avatar: a.avatar, bot: true }).collect());
        }
    });
    let send = move |body: serde_json::Value| {
        let Some(token) = state.token() else { return };
        busy.set(true);
        err.set(None);
        spawn_local(async move {
            match api::save_project(&token, ws, id, &body).await {
                Ok(p) => {
                    let (new, gone) = (p.id, p.archived);
                    state.upsert_project(p);
                    close(state);
                    if gone { state.board.set(None) } else if id.is_none() { state.open_board(new) }
                }
                Err(e) => {
                    show_err(state, err, e);
                    busy.set(false);
                }
            }
        });
    };
    let submit = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let Some(f) = form.get_untracked() else { return };
        let Ok(data) = web_sys::FormData::new_with_form(&f) else { return };
        let mut bots = others.get_value();
        bots.extend(data.get_all("bot").iter().filter_map(|v| v.as_string()?.parse::<i64>().ok()));
        let key = key.get_untracked().unwrap_or_else(|| suggest_key(&name.get_untracked()));
        send(serde_json::json!({ "name": name.get_untracked(), "key": key, "bot_ids": bots }));
    };
    view! {
        <Modal title=if id.is_some() { "Project settings" } else { "New project" }>
            <form class="stack" node_ref=form on:submit=submit autocomplete="off">
                {id.is_none().then(|| view! { <p class="muted">"A project is a board of tasks. Everyone in the workspace can use it, except guests."</p> })}
                <div class="pair">
                    {field("Name", view! { <input maxlength="64" placeholder="WeMail" prop:value=name on:input=move |e| name.set(event_target_value(&e)) /> }.into_any())}
                    {id.is_none().then(|| field("Key", view! {
                        <input maxlength="10" placeholder="WEM" prop:value=move || key.get().unwrap_or_else(|| suggest_key(&name.get()))
                            on:input=move |e| key.set(Some(event_target_value(&e).to_uppercase())) />
                    }.into_any()))}
                </div>
                {id.is_none().then(|| view! { <p class="muted small">{move || {
                    format!("Tasks are named after the key, like {}-1. It can't change later.", key.get().unwrap_or_else(|| suggest_key(&name.get())))
                }}</p> })}
                {move || (!agents.with(Vec::is_empty)).then(|| view! {
                    <div class="field">"AI agents that can use it"
                        <div class="checklist">{agents.get().into_iter().map(|a| view! {
                            <label class="check"><input type="checkbox" name="bot" value=a.id.to_string() checked=has.contains(&a.id) /><span>{a.display_name}</span></label>
                        }.into_any()).collect_view()}</div>
                        <span class="muted small">"They can read, add and change its tasks, and you can give them tasks."</span>
                    </div>
                })}
                <ErrorLine err/>
                <div class="actions">
                    <button class="primary" disabled=busy>{if id.is_some() { "Save" } else { "Create project" }}</button>
                    {id.map(|_| view! {
                        <button type="button" class="danger-link" on:click=move |_| {
                            if sure.get_untracked() { send(serde_json::json!({ "archived": true })) } else { sure.set(true) }
                        }>{move || if sure.get() { "Really archive?" } else { "Archive project" }}</button>
                    })}
                </div>
            </form>
        </Modal>
    }
}
