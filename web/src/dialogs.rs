//! Modal dialogs for workspaces, channels and invites.

use leptos::ev;
use leptos::html;
use leptos::prelude::*;
use leptos::task::spawn_local;
use wasm_bindgen::prelude::wasm_bindgen;

use crate::api::{self, ApiError, Member};
use crate::state::AppState;
use crate::Avatar;

#[derive(Clone, Debug, PartialEq)]
pub enum Dialog {
    NewWorkspace,
    /// Join with an invite link or code (may be pre-filled).
    Join(String),
    NewChannel(i64),
    Invite(i64),
    Members(i64),
    /// Add people to a private channel.
    AddPeople(i64),
    /// A workspace's AI agents.
    Agents(i64),
    /// Create a project in a workspace, or change one.
    Project(i64, Option<api::Project>),
    /// Create a task.
    NewTask(crate::projects::Draft),
    /// Your name and photo.
    Profile,
    /// Search message text (with an initial query).
    Search(String),
}

pub fn close(state: AppState) {
    state.dialog.set(None);
}

/// Accepts a full invite link or a bare code.
pub fn invite_code(input: &str) -> String {
    let s = input.trim().trim_end_matches('/');
    s.rsplit('/').next().unwrap_or(s).to_string()
}

/// Lowercase, hyphens for spaces, only allowed characters.
fn channel_slug(s: &str) -> String {
    s.trim()
        .trim_start_matches('#')
        .to_lowercase()
        .chars()
        .map(|c| if c.is_whitespace() { '-' } else { c })
        .filter(|c| c.is_ascii_alphanumeric() || *c == '-' || *c == '_')
        .take(40)
        .collect()
}

#[component]
pub fn Dialogs() -> impl IntoView {
    let dialog = expect_context::<AppState>().dialog;
    move || {
        dialog.get().map(|d| match d {
            Dialog::NewWorkspace => view! { <NewWorkspace/> }.into_any(),
            Dialog::Join(code) => view! { <Join code/> }.into_any(),
            Dialog::NewChannel(ws) => view! { <NewChannel ws/> }.into_any(),
            Dialog::Invite(ws) => view! { <InviteDialog ws/> }.into_any(),
            Dialog::Members(ws) => view! { <Members ws/> }.into_any(),
            Dialog::AddPeople(conv) => view! { <AddPeople conv/> }.into_any(),
            Dialog::Agents(ws) => view! { <crate::agents::Agents ws/> }.into_any(),
            Dialog::Project(ws, project) => view! { <crate::projects::ProjectForm ws project/> }.into_any(),
            Dialog::NewTask(draft) => view! { <crate::projects::NewTask draft/> }.into_any(),
            Dialog::Profile => view! { <Profile/> }.into_any(),
            Dialog::Search(q) => view! { <Search initial=q/> }.into_any(),
        })
    }
}

#[component]
pub fn Modal(#[prop(into)] title: String, children: Children) -> impl IntoView {
    let state = expect_context::<AppState>();
    view! {
        <div class="overlay" on:click=move |_| close(state)>
            <div class="modal" role="dialog" on:click=|e| e.stop_propagation()>
                <header>
                    <h2>{crate::with_lock(title)}</h2>
                    <button class="icon i-close" title="Close" on:click=move |_| close(state)></button>
                </header>
                {children()}
            </div>
        </div>
    }
}

/// Focuses the element once it's mounted.
fn autofocus(r: NodeRef<html::Input>) {
    Effect::new(move |_| {
        if let Some(i) = r.get() {
            let _ = i.focus();
        }
    });
}

pub fn show_err(state: AppState, err: RwSignal<Option<String>>, e: ApiError) {
    if matches!(e, ApiError::Unauthorized) {
        close(state);
        state.sign_out();
    } else {
        err.set(Some(e.to_string()));
    }
}

/// Reloads conversations and selects a workspace channel (by name, else the first one).
async fn open_workspace(state: AppState, token: &str, ws: i64, prefer: &str) {
    if let Ok(convs) = api::conversations(token).await {
        state.convs.set(convs);
    }
    let chans = untrack(|| state.channels(ws));
    if let Some(c) = chans.iter().find(|c| c.name.as_deref() == Some(prefer)).or(chans.first()) {
        state.select(c.id);
    }
}

#[component]
fn NewWorkspace() -> impl IntoView {
    let state = expect_context::<AppState>();
    let name = RwSignal::new(String::new());
    let err = RwSignal::new(None::<String>);
    let busy = RwSignal::new(false);
    let input = NodeRef::new();
    autofocus(input);
    let submit = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let (Some(token), n) = (state.token(), name.get_untracked()) else { return };
        busy.set(true);
        spawn_local(async move {
            match api::create_workspace(&token, n.trim()).await {
                Ok(ws) => {
                    state.upsert_workspace(ws.clone());
                    open_workspace(state, &token, ws.id, "general").await;
                    close(state);
                }
                Err(e) => show_err(state, err, e),
            }
            busy.set(false);
        });
    };
    view! {
        <Modal title="New workspace">
            <form class="stack" on:submit=submit>
                <p class="muted">"A workspace holds channels for a team or project. You can invite members and guests."</p>
                <input node_ref=input placeholder="Workspace name, e.g. Acme" maxlength="64" prop:value=name
                    on:input=move |e| name.set(event_target_value(&e)) />
                <ErrorLine err/>
                <button class="primary" disabled=move || busy.get() || name.with(|n| n.trim().is_empty())>"Create workspace"</button>
            </form>
        </Modal>
    }
}

#[component]
fn Join(code: String) -> impl IntoView {
    let state = expect_context::<AppState>();
    let text = RwSignal::new(code);
    let preview = RwSignal::new(None::<api::Invite>);
    let err = RwSignal::new(None::<String>);
    let busy = RwSignal::new(false);
    let input = NodeRef::new();
    autofocus(input);

    // Preview the invite whenever the code changes.
    Effect::new(move |_| {
        let code = invite_code(&text.get());
        preview.set(None);
        err.set(None);
        let Some(token) = state.token() else { return };
        if code.len() < 10 {
            return;
        }
        spawn_local(async move {
            match api::get_invite(&token, &code).await {
                Ok(inv) if text.try_get_untracked().is_some_and(|t| invite_code(&t) == code) => preview.set(Some(inv)),
                Ok(_) => {}
                Err(e) => show_err(state, err, e),
            }
        });
    });

    let join = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let Some(token) = state.token() else { return };
        let code = invite_code(&text.get_untracked());
        busy.set(true);
        spawn_local(async move {
            match api::accept_invite(&token, &code).await {
                Ok(ws) => {
                    state.upsert_workspace(ws.clone());
                    open_workspace(state, &token, ws.id, "general").await;
                    close(state);
                }
                Err(e) => show_err(state, err, e),
            }
            busy.set(false);
        });
    };

    view! {
        <Modal title="Join a workspace">
            <form class="stack" on:submit=join>
                <input node_ref=input placeholder="Paste an invite link or code" prop:value=text
                    on:input=move |e| text.set(event_target_value(&e)) />
                {move || preview.get().map(|inv| view! {
                    <div class="invite-card">
                        <div class="name">{inv.workspace_name}</div>
                        <div class="muted small">
                            {format!("{} invited you as a {}", inv.invited_by.display_name, inv.role)}
                            {(inv.role == "guest").then_some(". You'll see only the channels shared with you.")}
                        </div>
                    </div>
                })}
                <ErrorLine err/>
                <button class="primary" disabled=move || busy.get() || preview.with(Option::is_none)>"Join workspace"</button>
            </form>
        </Modal>
    }
}

#[component]
fn NewChannel(ws: i64) -> impl IntoView {
    let state = expect_context::<AppState>();
    let name = RwSignal::new(String::new());
    let private = RwSignal::new(false);
    let err = RwSignal::new(None::<String>);
    let busy = RwSignal::new(false);
    let input = NodeRef::new();
    autofocus(input);
    let submit = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let Some(token) = state.token() else { return };
        let (n, p) = (channel_slug(&name.get_untracked()), private.get_untracked());
        busy.set(true);
        spawn_local(async move {
            match api::create_channel(&token, ws, &n, p).await {
                Ok(c) => {
                    let id = c.id;
                    state.upsert_conv(c);
                    state.select(id);
                    close(state);
                }
                Err(e) => show_err(state, err, e),
            }
            busy.set(false);
        });
    };
    view! {
        <Modal title="New channel">
            <form class="stack" on:submit=submit>
                <label class="prefix">
                    <span>"#"</span>
                    <input node_ref=input placeholder="e.g. launch-plan" prop:value=name
                        on:input=move |e| name.set(channel_slug(&event_target_value(&e))) />
                </label>
                <label class="check">
                    <input type="checkbox" prop:checked=private on:change=move |e| private.set(event_target_checked(&e)) />
                    <span>
                        <b>"Private"</b>
                        <span class="muted small">" Only people you add can see it. Otherwise everyone in the workspace (not guests) is in it."</span>
                    </span>
                </label>
                <ErrorLine err/>
                <button class="primary" disabled=move || busy.get() || name.with(String::is_empty)>"Create channel"</button>
            </form>
        </Modal>
    }
}

#[component]
fn InviteDialog(ws: i64) -> impl IntoView {
    let state = expect_context::<AppState>();
    let guest = RwSignal::new(false);
    let picked = RwSignal::new(Vec::<i64>::new());
    let link = RwSignal::new(None::<String>);
    let copied = RwSignal::new(false);
    let link_input = NodeRef::<leptos::html::Input>::new();
    let err = RwSignal::new(None::<String>);
    let busy = RwSignal::new(false);
    let ws_name = state.workspaces.with_untracked(|w| w.iter().find(|w| w.id == ws).map(|w| w.name.clone()));

    let create = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let Some(token) = state.token() else { return };
        let (role, chans) = if guest.get_untracked() { ("guest", picked.get_untracked()) } else { ("member", vec![]) };
        busy.set(true);
        spawn_local(async move {
            match api::create_invite(&token, ws, role, &chans).await {
                Ok(inv) => {
                    // The server also hosts the web app, so the link works in a browser.
                    let origin = match api::server() {
                        s if s.is_empty() => window().location().origin().unwrap_or_default(),
                        s => s,
                    };
                    link.set(Some(format!("{origin}/invite/{}", inv.code)));
                    copied.set(false);
                }
                Err(e) => show_err(state, err, e),
            }
            busy.set(false);
        });
    };
    let copy = move |_| {
        if let Some(l) = link.get_untracked() {
            // Select it too, so Ctrl+C works if the clipboard isn't available.
            if let Some(i) = link_input.get_untracked() {
                i.select();
            }
            let done = window().navigator().clipboard().write_text(&l);
            spawn_local(async move {
                match wasm_bindgen_futures::JsFuture::from(done).await {
                    Ok(_) => copied.set(true),
                    Err(_) => err.set(Some("Couldn't copy it. Press Ctrl+C to copy the selected link.".into())),
                }
            });
        }
    };
    let reset = move || {
        link.set(None);
        err.set(None);
    };

    view! {
        <Modal title=format!("Invite to {}", ws_name.unwrap_or_default())>
            <form class="stack" on:submit=create>
                <div class="segmented">
                    <button type="button" class:on=move || !guest.get() on:click=move |_| { guest.set(false); reset(); }>"Member"</button>
                    <button type="button" class:on=move || guest.get() on:click=move |_| { guest.set(true); reset(); }>"Guest"</button>
                </div>
                <p class="muted small">
                    {move || if guest.get() {
                        "Guests, like business partners, only see the channels you pick. You can revoke access anytime."
                    } else {
                        "Members join every public channel and can create channels."
                    }}
                </p>
                <Show when=move || guest.get()>
                    <div class="checklist">
                        <For each=move || state.channels(ws) key=|c| c.id let:c>
                            {
                                let id = c.id;
                                view! {
                                    <label class="check">
                                        <input type="checkbox" prop:checked=move || picked.with(|p| p.contains(&id))
                                            on:change=move |e| {
                                                let on = event_target_checked(&e);
                                                picked.update(|p| { p.retain(|x| *x != id); if on { p.push(id) } });
                                                reset();
                                            } />
                                        <span>{crate::with_lock(crate::channel_label(&c))}</span>
                                    </label>
                                }
                            }
                        </For>
                    </div>
                </Show>
                <ErrorLine err/>
                {move || match link.get() {
                    Some(l) => view! {
                        <div class="copy-row">
                            <input node_ref=link_input readonly prop:value=l on:focus=|e| { let _ = event_target::<web_sys::HtmlInputElement>(&e).select(); } />
                            <button type="button" class="primary" on:click=copy>{move || if copied.get() { "Copied" } else { "Copy" }}</button>
                        </div>
                        <p class="muted small">"Anyone with this link can join for the next 7 days."</p>
                    }.into_any(),
                    None => view! {
                        <button class="primary" disabled=move || busy.get() || (guest.get() && picked.with(Vec::is_empty))>
                            "Create invite link"
                        </button>
                    }.into_any(),
                }}
            </form>
        </Modal>
    }
}

#[component]
fn Members(ws: i64) -> impl IntoView {
    let state = expect_context::<AppState>();
    let members = RwSignal::new(None::<Vec<Member>>);
    let err = RwSignal::new(None::<String>);
    let (my_role, ws_name) = state.workspaces.with_untracked(|w| {
        w.iter().find(|w| w.id == ws).map(|w| (w.role.clone(), w.name.clone())).unwrap_or_default()
    });
    let owner = my_role == "owner";
    let me = state.me();

    let load = move || {
        let Some(token) = state.token() else { return };
        spawn_local(async move {
            match api::members(&token, ws).await {
                Ok(m) => members.set(Some(m)),
                Err(e) => show_err(state, err, e),
            }
        });
    };
    load();
    let remove = move |user: i64| {
        let Some(token) = state.token() else { return };
        spawn_local(async move {
            match api::remove_member(&token, ws, user).await {
                Ok(()) if user == me => close(state),
                Ok(()) => load(),
                Err(e) => show_err(state, err, e),
            }
        });
    };

    view! {
        <Modal title=format!("People in {ws_name}")>
            <div class="stack">
                <ul class="people">
                    {move || members.get().unwrap_or_default().into_iter().map(|m| {
                        let user = api::User { id: m.id, username: m.username.clone(), display_name: m.display_name.clone(), avatar: m.avatar.clone(), bot: m.role == "bot" };
                        let id = m.id;
                        let is_guest = m.role == "guest";
                        let action = if owner && id != me && m.role != "bot" {
                            Some(if m.role == "guest" { "Revoke access" } else { "Remove" })
                        } else {
                            None
                        };
                        view! {
                            <li>
                                <Avatar user small=true/>
                                <span class="grow"><span class="name">{m.display_name}</span> <span class="muted">"@"{m.username}</span></span>
                                <span class="pill" class:guest=is_guest>{m.role}</span>
                                {action.map(|label| view! { <button class="danger-link" on:click=move |_| remove(id)>{label}</button> })}
                            </li>
                        }
                    }).collect_view()}
                </ul>
                <Show when=move || members.with(Option::is_none) && err.with(Option::is_none)>
                    <p class="muted">"Loading…"</p>
                </Show>
                <ErrorLine err/>
                <button class="danger-link left" on:click=move |_| remove(me)>"Leave workspace"</button>
            </div>
        </Modal>
    }
}

#[component]
fn AddPeople(conv: i64) -> impl IntoView {
    let state = expect_context::<AppState>();
    let ws = state.convs.with_untracked(|cs| cs.iter().find(|c| c.id == conv).and_then(|c| c.workspace_id));
    let members = RwSignal::new(Vec::<Member>::new());
    let query = RwSignal::new(String::new());
    let err = RwSignal::new(None::<String>);
    let input = NodeRef::new();
    autofocus(input);

    if let (Some(ws), Some(token)) = (ws, state.token()) {
        spawn_local(async move {
            match api::members(&token, ws).await {
                Ok(m) => members.set(m),
                Err(e) => show_err(state, err, e),
            }
        });
    }
    // Workspace people not yet in the channel, filtered by the query.
    let candidates = move || {
        let in_channel: Vec<i64> =
            state.convs.with(|cs| cs.iter().find(|c| c.id == conv).map(|c| c.members.iter().map(|u| u.id).collect()))
                .unwrap_or_default();
        let q = query.get().trim().to_lowercase();
        members.get().into_iter()
            .filter(|m| !in_channel.contains(&m.id))
            .filter(|m| m.username.contains(&q) || m.display_name.to_lowercase().contains(&q))
            .collect::<Vec<_>>()
    };
    let add = move |username: String| {
        let Some(token) = state.token() else { return };
        spawn_local(async move {
            match api::add_channel_member(&token, conv, &username).await {
                Ok(c) => state.upsert_conv(c),
                Err(e) => show_err(state, err, e),
            }
        });
    };
    let title = state.convs.with_untracked(|cs| {
        cs.iter().find(|c| c.id == conv).map(|c| format!("Add people to {}", crate::channel_label(c))).unwrap_or_default()
    });

    view! {
        <Modal title>
            <div class="stack">
                <input node_ref=input placeholder="Search people in this workspace" prop:value=query
                    on:input=move |e| query.set(event_target_value(&e)) />
                <ul class="people">
                    {move || candidates().into_iter().map(|m| {
                        let user = api::User { id: m.id, username: m.username.clone(), display_name: m.display_name.clone(), avatar: m.avatar.clone(), bot: m.role == "bot" };
                        let username = m.username.clone();
                        view! {
                            <li>
                                <Avatar user small=true/>
                                <span class="grow"><span class="name">{m.display_name}</span> <span class="muted">"@"{m.username}</span></span>
                                {(m.role == "guest").then(|| view! { <span class="pill guest">"guest"</span> })}
                                {(m.role == "bot").then(|| view! { <span class="bot-tag">"BOT"</span> })}
                                <button class="ghost" on:click=move |_| add(username.clone())>"Add"</button>
                            </li>
                        }
                    }).collect_view()}
                </ul>
                <ErrorLine err/>
            </div>
        </Modal>
    }
}

#[component]
pub fn ErrorLine(err: RwSignal<Option<String>>) -> impl IntoView {
    move || err.get().map(|e| view! { <p class="error">{e}</p> })
}

#[component]
fn Profile() -> impl IntoView {
    let state = expect_context::<AppState>();
    let me = move || state.session.with(|s| s.as_ref().map(|s| s.user.clone()));
    let name = RwSignal::new(me().map(|u| u.display_name).unwrap_or_default());
    let err = RwSignal::new(None::<String>);
    let busy = RwSignal::new(false);
    let saved = RwSignal::new(false);
    let file = NodeRef::<html::Input>::new();

    let on_file = move |_| {
        let Some(f) = file.get_untracked().and_then(|i| i.files()).and_then(|l| l.get(0)) else { return };
        let Some(token) = state.token() else { return };
        busy.set(true);
        err.set(None);
        spawn_local(async move {
            match api::set_avatar(&token, &f).await {
                Ok(u) => state.update_user(u),
                Err(e) => show_err(state, err, e),
            }
            busy.try_set(false);
        });
    };
    let remove = move |_| {
        let Some(token) = state.token() else { return };
        busy.set(true);
        spawn_local(async move {
            match api::clear_avatar(&token).await {
                Ok(u) => state.update_user(u),
                Err(e) => show_err(state, err, e),
            }
            busy.try_set(false);
        });
    };
    let submit = move |e: ev::SubmitEvent| {
        e.prevent_default();
        let Some(token) = state.token() else { return };
        let n = name.get_untracked();
        busy.set(true);
        err.set(None);
        spawn_local(async move {
            match api::update_me(&token, n.trim()).await {
                Ok(u) => {
                    state.update_user(u);
                    saved.try_set(true);
                }
                Err(e) => show_err(state, err, e),
            }
            busy.try_set(false);
        });
    };
    view! {
        <Modal title="Profile">
            <form class="stack" on:submit=submit>
                <div class="profile-photo">
                    {move || me().map(|u| view! { <Avatar user=u/> })}
                    <div class="stack-tight">
                        <button type="button" class="ghost" disabled=busy
                            on:click=move |_| if let Some(f) = file.get() { f.click() }>"Upload photo"</button>
                        <Show when=move || me().is_some_and(|u| u.avatar.is_some())>
                            <button type="button" class="danger-link left" disabled=busy on:click=remove>"Remove photo"</button>
                        </Show>
                    </div>
                    <input type="file" accept="image/png,image/jpeg,image/gif,image/webp" hidden node_ref=file on:change=on_file/>
                </div>
                <label class="stack-tight">
                    <span class="muted small">"Display name"</span>
                    <input maxlength="64" prop:value=name on:input=move |e| { name.set(event_target_value(&e)); saved.set(false); }/>
                </label>
                {move || me().map(|u| view! { <p class="muted small">"Username: @"{u.username}</p> })}
                <ErrorLine err/>
                <button class="primary" disabled=move || busy.get() || name.get().trim().is_empty()>
                    {move || if saved.get() { "Saved" } else { "Save" }}
                </button>
            </form>
            <ThemePicker/>
        </Modal>
    }
}

#[wasm_bindgen]
extern "C" {
    /// In index.html, which also applies the saved choice before the first paint.
    #[wasm_bindgen(js_name = setTheme)]
    fn set_theme(theme: &str);
}

/// Dark or Light, saved in this browser as soon as it's picked.
#[component]
fn ThemePicker() -> impl IntoView {
    let light = RwSignal::new(document().document_element().is_some_and(|e| e.has_attribute("data-theme")));
    let option = move |value: &'static str, label: &'static str| {
        let on = move || light.get() == (value == "light");
        view! {
            <button type="button" class:on=on aria-pressed=move || on().to_string()
                on:click=move |_| { set_theme(value); light.set(value == "light"); }>{label}</button>
        }
    };
    view! {
        <div class="stack-tight theme" role="group" aria-label="Theme">
            <span class="muted small">"Theme"</span>
            <div class="segmented">{option("dark", "Dark")}{option("light", "Light")}</div>
        </div>
    }
}

#[component]
fn Search(initial: String) -> impl IntoView {
    let state = expect_context::<AppState>();
    let query = RwSignal::new(initial);
    let results = RwSignal::new(None::<Vec<api::Message>>);
    let seq = StoredValue::new(0u32);
    let input = NodeRef::<html::Input>::new();
    autofocus(input);
    // Searches as you type; ignores responses that arrive out of order.
    Effect::new(move |_| {
        let q = query.get();
        let Some(token) = state.token() else { return };
        seq.update_value(|s| *s += 1);
        let my = seq.get_value();
        if q.trim().is_empty() {
            results.set(None);
            return;
        }
        spawn_local(async move {
            let r = api::search(&token, q.trim()).await;
            if seq.try_get_value() == Some(my) {
                results.try_set(Some(r.unwrap_or_default()));
            }
        });
    });
    let label = move |conv: i64| {
        state.convs.with(|cs| cs.iter().find(|c| c.id == conv).map(|c| {
            if c.is_task() { c.name.clone().unwrap_or_default() } else if c.is_channel() { crate::channel_label(c) } else { crate::other_member(c, state.me()).display_name }
        })).unwrap_or_default()
    };
    view! {
        <Modal title="Search messages">
            <div class="stack">
                <input node_ref=input placeholder="Search…" prop:value=query on:input=move |e| query.set(event_target_value(&e))/>
                {move || match results.get() {
                    None => view! { <p class="muted small">"Words match from their start: “lau pla” finds “launch plan”."</p> }.into_any(),
                    Some(r) if r.is_empty() => view! { <p class="muted">"No messages found."</p> }.into_any(),
                    Some(r) => view! {
                        <ul class="results">
                            {r.into_iter().map(|m| {
                                let (conv, id) = (m.conversation_id, m.id);
                                view! {
                                    <li on:click=move |_| { close(state); state.jump_to(conv, id); }>
                                        <div class="result-meta">
                                            <span class="name">{crate::author_name(state, m.author_id)}</span>
                                            <span class="muted small">{crate::with_lock(label(conv))}" · "{crate::time_hm(&m.created_at)}</span>
                                        </div>
                                        <div class="quote-text">{m.summary()}</div>
                                    </li>
                                }
                            }).collect_view()}
                        </ul>
                    }.into_any(),
                }}
            </div>
        </Modal>
    }
}
