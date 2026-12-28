mod api;
mod agents;
mod dialogs;
mod projects;
mod state;

use leptos::ev;
use leptos::html;
use leptos::prelude::*;
use leptos::task::spawn_local;
use wasm_bindgen::JsCast;

use api::{Attachment, Conversation, User};
use dialogs::{Dialog, Dialogs};
use state::{AppState, Status, UiMessage};

fn main() {
    console_error_panic_hook_lite();
    mount_to_body(App);
}

fn console_error_panic_hook_lite() {
    std::panic::set_hook(Box::new(|info| {
        web_sys::console::error_1(&info.to_string().into());
    }));
}

#[component]
fn App() -> impl IntoView {
    let state = AppState::new();
    provide_context(state);
    view! {
        <Show when=move || state.session.with(Option::is_some) fallback=|| view! { <Login/> }>
            <Chat/>
        </Show>
    }
}

// ---------- helpers ----------

pub fn other_member(c: &Conversation, me: i64) -> User {
    c.members.iter().chain(&c.former_members).find(|u| u.id != me).or(c.members.first()).cloned().unwrap_or(User {
        id: 0,
        username: "?".into(),
        display_name: "Unknown".into(),
        avatar: None,
        bot: false,
    })
}

pub fn time_hm(iso: &str) -> String {
    let d = js_sys::Date::new(&iso.into());
    format!("{:02}:{:02}", d.get_hours(), d.get_minutes())
}

fn millis(iso: &str) -> f64 {
    js_sys::Date::new(&iso.into()).get_time()
}

#[component]
pub fn Avatar(user: User, #[prop(optional)] small: bool) -> impl IntoView {
    if let Some(key) = &user.avatar {
        return view! { <img class="avatar" class:small=small src=api::avatar_url(key) alt=""/> }.into_any();
    }
    let initial = user.display_name.chars().next().unwrap_or('?').to_uppercase().to_string();
    view! {
        <div class="avatar" class:small=small>{initial}</div>
    }
    .into_any()
}

// ---------- login ----------

#[component]
fn Login() -> impl IntoView {
    let state = expect_context::<AppState>();
    // An invite link most likely brings someone new.
    let invite = RwSignal::new(state.pending_invite.get_untracked().unwrap_or_default());
    let invited = !invite.get_untracked().is_empty();
    let signup = RwSignal::new(invited);
    let username = RwSignal::new(String::new());
    let password = RwSignal::new(String::new());
    let error = RwSignal::new(None::<String>);
    let busy = RwSignal::new(false);
    let desktop = api::is_desktop();
    let server = RwSignal::new(api::server());

    let submit = move |ev: ev::SubmitEvent| {
        ev.prevent_default();
        if busy.get_untracked() {
            return;
        }
        busy.set(true);
        error.set(None);
        if desktop {
            api::set_server(&server.get_untracked());
        }
        if signup.get_untracked() {
            let code = dialogs::invite_code(&invite.get_untracked());
            state.pending_invite.set((!code.is_empty()).then_some(code));
        }
        let (u, p, is_signup) = (username.get_untracked(), password.get_untracked(), signup.get_untracked());
        spawn_local(async move {
            let res = if is_signup {
                api::signup(&u, &p, state.pending_invite.get_untracked().as_deref()).await
            } else {
                api::login(&u, &p).await
            };
            busy.set(false);
            match res {
                Ok(s) => state.sign_in(s),
                Err(e) => error.set(Some(e.to_string())),
            }
        });
    };

    view! {
        <main class="login">
            <form class="card" on:submit=submit>
                <h1>"meown"</h1>
                <p class="muted">{move || match (signup.get(), invited) {
                    (true, true) => "You're invited! Create your account to join.",
                    (true, false) => "Create your account",
                    (false, true) => "Sign in to accept your invite.",
                    _ => "Welcome back",
                }}</p>
                {desktop.then(|| view! {
                    <label class="field">
                        <span class="muted small">"Server"</span>
                        <input placeholder=api::DEFAULT_DESKTOP_SERVER prop:value=server
                            on:input=move |e| server.set(event_target_value(&e)) />
                    </label>
                })}
                <input placeholder="Username" autocomplete="username" autofocus
                    prop:value=username on:input=move |e| username.set(event_target_value(&e)) />
                <input type="password" placeholder="Password"
                    autocomplete=move || if signup.get() { "new-password" } else { "current-password" }
                    prop:value=password on:input=move |e| password.set(event_target_value(&e)) />
                <Show when=move || signup.get()>
                    <input placeholder="Invite link or code" autocomplete="off"
                        prop:value=invite on:input=move |e| {
                            let v = event_target_value(&e);
                            // A full link also says which server to join.
                            if let Some((origin, _)) = v.trim().split_once("/invite/").filter(|(o, _)| desktop && o.starts_with("http")) {
                                server.set(origin.to_string());
                            }
                            invite.set(v);
                        } />
                </Show>
                <Show when=move || error.with(Option::is_some)>
                    <p class="error">{move || error.get()}</p>
                </Show>
                <button class="primary" disabled=busy>
                    {move || if signup.get() { "Sign up" } else { "Sign in" }}
                </button>
                <button type="button" class="link" on:click=move |_| { signup.update(|s| *s = !*s); error.set(None); }>
                    {move || if signup.get() { "Have an account? Sign in" } else { "New here? Create an account" }}
                </button>
            </form>
        </main>
    }
}

// ---------- chat ----------

#[component]
fn Chat() -> impl IntoView {
    let state = expect_context::<AppState>();
    let switcher = RwSignal::new(false);
    let dialog = state.dialog;

    // An /invite/<code> link opened before (or after) signing in.
    Effect::new(move |_| {
        if let Some(code) = state.pending_invite.get() {
            state.pending_invite.set(None);
            let _ = window().history().and_then(|h| h.replace_state_with_url(&wasm_bindgen::JsValue::NULL, "", Some("/")));
            dialog.set(Some(Dialog::Join(code)));
        }
    });

    // Global shortcuts: Ctrl/Cmd+K new message, Alt+Up/Down switch conversation, Esc close.
    let handle = window_event_listener(ev::keydown, move |e| {
        let k = e.key();
        if (e.ctrl_key() || e.meta_key()) && e.shift_key() && k.eq_ignore_ascii_case("f") {
            e.prevent_default();
            dialog.set(Some(Dialog::Search(String::new())));
        } else if (e.ctrl_key() || e.meta_key()) && k.eq_ignore_ascii_case("k") {
            e.prevent_default();
            switcher.update(|s| *s = !*s);
        } else if k == "Escape" {
            switcher.set(false);
            dialog.set(None);
            state.lightbox.set(None);
        } else if e.alt_key() && (k == "ArrowUp" || k == "ArrowDown") {
            e.prevent_default();
            let ids = untrack(|| state.sidebar_order());
            if ids.is_empty() {
                return;
            }
            let cur = state.selected.get_untracked().and_then(|s| ids.iter().position(|i| *i == s));
            let next = match (cur, k.as_str()) {
                (None, _) => 0,
                (Some(i), "ArrowUp") => i.saturating_sub(1),
                (Some(i), _) => (i + 1).min(ids.len() - 1),
            };
            state.select(ids[next]);
        }
    });
    on_cleanup(move || handle.remove());
    // Coming back to the window counts as reading the open conversation.
    let focus = window_event_listener(ev::focus, move |_| {
        if let Some(c) = state.selected.get_untracked() {
            state.mark_read(c);
        }
    });
    on_cleanup(move || focus.remove());

    Effect::new(move |_| {
        let n: u32 = state.unread.with(|u| u.values().sum());
        document().set_title(&if n > 0 { format!("({n}) Meown") } else { "Meown".into() });
    });

    view! {
        <div class="app">
            <Sidebar switcher/>
            <Show when=move || state.selected.with(Option::is_some)
                fallback=move || if let Some(id) = state.board.get() { view! { <projects::Board id/> }.into_any() } else { view! {
                    <section class="empty">
                        <p>"Pick a conversation, or start one with " <kbd>"Ctrl"</kbd> " " <kbd>"K"</kbd></p>
                    </section>
                }.into_any() }>
                <ConversationView/>
            </Show>
            <Show when=move || switcher.get()>
                <Switcher open=switcher/>
            </Show>
            <Dialogs/>
            <Lightbox/>
        </div>
    }
}

#[component]
fn Sidebar(switcher: RwSignal<bool>) -> impl IntoView {
    let state = expect_context::<AppState>();
    let dialog = expect_context::<AppState>().dialog;
    let me = move || state.session.with(|s| s.as_ref().map(|s| s.user.clone()));
    view! {
        <aside class="sidebar">
            <header>
                <button class="me-button" title="Profile" on:click=move |_| dialog.set(Some(Dialog::Profile))>
                    {move || me().map(|u| view! { <Avatar user=u small=true/> })}
                    <span class="grow">
                        <span class="me">{move || me().map(|u| u.display_name)}</span>
                        <span class="status">
                            <span class="dot" class:online=move || state.online.get()></span>
                            {move || if state.online.get() { "Connected" } else { "Reconnecting…" }}
                        </span>
                    </span>
                </button>
                <button class="icon i-signout" title="Sign out" on:click=move |_| state.sign_out()></button>
            </header>
            <button class="new" on:click=move |_| switcher.set(true)>
                "New message" <kbd>"Ctrl K"</kbd>
            </button>
            <nav>
                <Show when=move || state.convs.with(|cs| cs.iter().any(|c| c.is_dm()))>
                    <div class="section">"Direct messages"</div>
                </Show>
                <For each=move || state.convs.with(|cs| cs.iter().filter(|c| c.is_dm()).cloned().collect::<Vec<_>>())
                    key=|c| (c.id, c.last_message.as_ref().map(|m| m.id),
                        c.members.iter().map(|u| (u.display_name.clone(), u.avatar.clone())).collect::<Vec<_>>()) let:c>
                    <ConvItem conv=c/>
                </For>
                <For each=move || state.workspaces.get() key=|w| (w.id, w.name.clone(), w.role.clone()) let:w>
                    <WorkspaceSection ws=w/>
                </For>
            </nav>
            <footer>
                <button class="link" on:click=move |_| dialog.set(Some(Dialog::NewWorkspace))>"+ New workspace"</button>
                <button class="link" on:click=move |_| dialog.set(Some(Dialog::Join(String::new())))>"Join with invite"</button>
            </footer>
        </aside>
    }
}

#[component]
fn WorkspaceSection(ws: api::Workspace) -> impl IntoView {
    let state = expect_context::<AppState>();
    let dialog = expect_context::<AppState>().dialog;
    let id = ws.id;
    let guest = ws.role == "guest";
    let owner = ws.role == "owner";
    view! {
        <div class="section ws">
            <span class="ws-name" title=ws.name.clone()>{ws.name.clone()}</span>
            {guest.then(|| view! { <span class="pill">"guest"</span> })}
            <span class="ws-actions">
                {(!guest).then(|| view! {
                    <button class="icon i-plus" title="New channel" on:click=move |_| dialog.set(Some(Dialog::NewChannel(id)))></button>
                    <button class="icon i-people" title="People" on:click=move |_| dialog.set(Some(Dialog::Members(id)))></button>
                    <button class="icon i-agent" title="AI agents" on:click=move |_| dialog.set(Some(Dialog::Agents(id)))></button>
                    <button class="icon i-board" title="New project" hidden=move || projects::any(state, id)
                        on:click=move |_| dialog.set(Some(Dialog::Project(id, None)))></button>
                })}
                {owner.then(|| view! {
                    <button class="icon i-mail" title="Invite people" on:click=move |_| dialog.set(Some(Dialog::Invite(id)))></button>
                })}
            </span>
        </div>
        <For each=move || state.channels(id) key=|c| (c.id, c.name.clone(), c.private, c.has_guests, c.last_message.as_ref().map(|m| m.id)) let:c>
            <ConvItem conv=c/>
        </For>
        {(!guest).then(|| view! { <projects::Section ws=id/> })}
    }
}

/// "#name" with a lock for private channels.
pub fn channel_label(c: &Conversation) -> String {
    format!("{}{}", if c.private { "🔒 " } else { "# " }, c.name.clone().unwrap_or_default())
}

/// Text that may hold a channel label, with its lock drawn as an icon.
pub fn with_lock(text: String) -> AnyView {
    match text.split_once("🔒 ") {
        Some((before, after)) => view! {
            {before.to_string()}<span class="lock i-lock" role="img" aria-label="Private"></span>{after.to_string()}
        }.into_any(),
        None => text.into_any(),
    }
}

#[component]
fn ConvItem(conv: Conversation) -> impl IntoView {
    if conv.is_channel() {
        return view! { <ChannelItem conv/> }.into_any();
    }
    view! { <DmItem conv/> }.into_any()
}

#[component]
fn ChannelItem(conv: Conversation) -> impl IntoView {
    let state = expect_context::<AppState>();
    let id = conv.id;
    let unread = move || state.unread.with(|u| u.get(&id).copied().unwrap_or(0));
    view! {
        <button class="conv channel" class:active=move || state.selected.get() == Some(id)
            class:unread=move || { unread() > 0 } on:click=move |_| state.select(id)>
            <span class="name">{with_lock(channel_label(&conv))}</span>
            {conv.has_guests.then(|| view! { <span class="pill" title="Guests can read this channel">"shared"</span> })}
            <Show when=move || { unread() > 0 }><span class="badge">{unread}</span></Show>
        </button>
    }
}

#[component]
fn DmItem(conv: Conversation) -> impl IntoView {
    let state = expect_context::<AppState>();
    let id = conv.id;
    let me = state.me();
    let other = other_member(&conv, me);
    let other_id = other.id;
    let preview = conv.last_message.as_ref().map(|m| {
        if m.author_id == me { format!("You: {}", m.summary()) } else { m.summary() }
    });
    let when = conv.last_message.as_ref().map(|m| time_hm(&m.created_at));
    let unread = move || state.unread.with(|u| u.get(&id).copied().unwrap_or(0));
    view! {
        <button class="conv" class:active=move || state.selected.get() == Some(id)
            class:unread=move || { unread() > 0 } on:click=move |_| state.select(id)>
            <span class="presence-wrap">
                <Avatar user=other.clone()/>
                <span class="presence" class:on=move || state.present.with(|p| p.contains(&other_id))></span>
            </span>
            <div class="conv-text">
                <div class="conv-top"><span class="name">{other.display_name.clone()}</span><span class="when">{when}</span></div>
                <div class="preview">{preview.unwrap_or_else(|| format!("@{}", other.username))}</div>
            </div>
            <Show when=move || { unread() > 0 }><span class="badge">{unread}</span></Show>
        </button>
    }
}

#[component]
fn ConversationView() -> impl IntoView {
    let state = expect_context::<AppState>();
    let list_ref = NodeRef::<html::Div>::new();
    let input_ref = NodeRef::<html::Textarea>::new();
    let at_bottom = StoredValue::new(true);

    let conv_id = move || state.selected.get().unwrap_or(0);
    let conv = move || {
        let id = conv_id();
        state.convs.with(|cs| cs.iter().find(|c| c.id == id).cloned())
    };
    // A direct message with a bot that was removed: there's nobody to write to.
    let no_reply = Memo::new(move |_| conv().is_some_and(|c| c.is_dm() && c.members.len() < 2));
    let dialog = expect_context::<AppState>().dialog;

    // Rows with a flag for whether to show the author header (grouping messages within 5 minutes).
    let rows = move || {
        let id = conv_id();
        state.messages.with(|all| {
            let Some(list) = all.get(&id) else { return vec![] };
            let mut prev: Option<&UiMessage> = None;
            list.iter()
                .map(|m| {
                    let head = prev.is_none_or(|p| {
                        p.author_id != m.author_id || millis(&m.created_at) - millis(&p.created_at) > 5.0 * 60_000.0
                    });
                    prev = Some(m);
                    (m.clone(), head)
                })
                .collect::<Vec<_>>()
        })
    };
    let loading = move || state.messages.with(|m| !m.contains_key(&conv_id()));

    let scroll_to_bottom = move || {
        request_animation_frame(move || {
            if let Some(el) = list_ref.try_get_untracked().flatten() {
                el.set_scroll_top(el.scroll_height());
            }
        });
    };

    // Switching conversations: jump to the bottom and focus the composer, except on touch screens,
    // where that would open the keyboard over the messages.
    Effect::new(move |_| {
        state.selected.track();
        at_bottom.set_value(true);
        scroll_to_bottom();
        let touch = window().match_media("(pointer: coarse)").ok().flatten().is_some_and(|m| m.matches());
        if let Some(i) = input_ref.get().filter(|_| !touch) {
            let _ = i.focus();
        }
    });
    // New messages: stay pinned to the bottom if the user was already there.
    Effect::new(move |_| {
        let _ = rows().len();
        state.steps.track();
        if at_bottom.get_value() {
            scroll_to_bottom();
        }
    });
    // Jumping to a message (search): scroll it into view once it's rendered, then let the flash fade.
    Effect::new(move |_| {
        let Some(id) = state.highlight.get() else { return };
        if !rows().iter().any(|(m, _)| m.id == Some(id)) {
            return;
        }
        at_bottom.set_value(false);
        request_animation_frame(move || {
            request_animation_frame(move || {
                if let Some(el) = document().get_element_by_id(&format!("m{id}")) {
                    let opts = web_sys::ScrollIntoViewOptions::new();
                    opts.set_block(web_sys::ScrollLogicalPosition::Center);
                    el.scroll_into_view_with_scroll_into_view_options(&opts);
                }
            });
        });
        set_timeout(move || if state.highlight.get_untracked() == Some(id) { state.highlight.set(None) },
            std::time::Duration::from_millis(2000));
    });

    let on_scroll = move |_| {
        let Some(el) = list_ref.get_untracked() else { return };
        let gap = el.scroll_height() - el.scroll_top() - el.client_height();
        at_bottom.set_value(gap < 40 && !state.has_newer.with_untracked(|h| h.contains_key(&conv_id())));
        if gap < 300 {
            state.load_newer(conv_id());
        }
        if el.scroll_top() < 300 {
            let before = el.scroll_height();
            let el2 = el.clone();
            state.load_older(conv_id(), move || {
                // Keep the visible messages in place after prepending older ones.
                request_animation_frame(move || el2.set_scroll_top(el2.scroll_top() + el2.scroll_height() - before));
            });
        }
    };

    let draft = move || state.drafts.with(|d| d.get(&conv_id()).cloned().unwrap_or_default());
    let set_draft = move |v: String| {
        let id = conv_id();
        state.drafts.update(|d| {
            d.insert(id, v);
        });
    };
    let autosize = move || {
        if let Some(t) = input_ref.try_get_untracked().flatten() {
            let _ = t.style(("height", "auto"));
            let h = t.scroll_height().min(200);
            let _ = t.style(("height", format!("{h}px")));
        }
    };
    // Commands matching a "/na" draft (before any space), for the picker above the composer.
    let matching_commands = move || {
        let d = draft();
        let Some(prefix) = d.strip_prefix('/').filter(|p| !p.contains(char::is_whitespace)) else { return vec![] };
        let prefix = prefix.to_lowercase();
        state.commands.with(|c| if c.0 == conv_id() {
            c.1.iter().filter(|c| c.command.starts_with(&prefix)).cloned().collect()
        } else {
            vec![]
        })
    };
    // The "@na" being typed, for the people picker: the draft before the @, and what follows it.
    let mention = RwSignal::new(None::<(String, String)>);
    let picked = RwSignal::new(0usize);
    let matching_people = move || {
        let Some((_, q)) = mention.get() else { return vec![] };
        let q = q.to_lowercase();
        let me = state.me();
        let mut list: Vec<User> = vec![];
        let members = conv().map(|c| if c.is_task() { projects::people(state, projects::project(state, &c)) } else { c.members }).unwrap_or_default();
        // Usernames first, then any word of a display name.
        for by_name in [false, true] {
            for u in &members {
                let username = u.username.starts_with(&q);
                let hit = if by_name { !username && u.display_name.to_lowercase().split(' ').any(|w| w.starts_with(&q)) } else { username };
                if hit && u.id != me && list.len() < 6 {
                    list.push(u.clone());
                }
            }
        }
        if list.len() == 1 && list[0].username == q {
            list.clear(); // typed in full: Enter should send
        }
        list
    };
    let pick_person = move |username: &str| {
        let (Some((before, q)), Some(t)) = (mention.get_untracked(), input_ref.get_untracked()) else { return };
        let old = t.value();
        let rest = old.get(before.len() + 1 + q.len()..).unwrap_or_default();
        let start = format!("{before}@{username} ");
        let caret = start.encode_utf16().count() as u32;
        let v = start + rest.strip_prefix(' ').unwrap_or(rest);
        t.set_value(&v);
        let _ = t.set_selection_range(caret, caret);
        let _ = t.focus();
        mention.set(None);
        set_draft(v);
    };
    // Enter while files are still uploading queues the send until they finish.
    let queued = RwSignal::new(false);
    let submit = move || {
        mention.set(None);
        let id = conv_id();
        let body = draft().trim().to_string();
        if body.is_empty() && !state.has_uploads(id) && !untrack(|| state.uploading(id)) {
            return;
        }
        if untrack(|| state.uploading(id)) {
            queued.set(true);
            return;
        }
        queued.set(false);
        if body.is_empty() && !state.has_uploads(id) {
            return;
        }
        if state.try_command(id, &body) {
            set_draft(String::new());
            return;
        }
        set_draft(String::new());
        at_bottom.set_value(true);
        state.send(id, body);
        request_animation_frame(autosize);
    };
    Effect::new(move |_| {
        if queued.get() && !state.uploading(conv_id()) {
            submit();
        }
    });
    Effect::new(move |_| {
        state.selected.track();
        queued.set(false);
        mention.set(None);
    });

    let file_ref = NodeRef::<html::Input>::new();
    let add_list = move |list: Option<web_sys::FileList>| {
        let Some(list) = list else { return };
        let files: Vec<web_sys::File> = (0..list.length()).filter_map(|i| list.get(i)).collect();
        if !files.is_empty() {
            state.add_files(conv_id(), files);
            if let Some(i) = input_ref.get_untracked() {
                let _ = i.focus();
            }
        }
    };
    // Drag and drop anywhere on the conversation. dragenter/leave fire for every child,
    // so count them to know when the drag has really left.
    let drag_depth = StoredValue::new(0i32);
    let dragging = RwSignal::new(false);
    let has_files = |e: &ev::DragEvent| {
        e.data_transfer().is_some_and(|d| d.types().iter().any(|t| t.as_string().as_deref() == Some("Files")))
    };

    view! {
        <section class="conversation" class:task=move || conv().is_some_and(|c| c.is_task()) class:dragging=move || dragging.get()
            on:dragenter=move |e: ev::DragEvent| {
                if has_files(&e) {
                    e.prevent_default();
                    drag_depth.update_value(|d| *d += 1);
                    dragging.set(true);
                }
            }
            on:dragover=move |e: ev::DragEvent| if has_files(&e) { e.prevent_default() }
            on:dragleave=move |_| {
                drag_depth.update_value(|d| *d -= 1);
                if drag_depth.get_value() <= 0 {
                    drag_depth.set_value(0);
                    dragging.set(false);
                }
            }
            on:drop=move |e: ev::DragEvent| {
                e.prevent_default();
                drag_depth.set_value(0);
                dragging.set(false);
                add_list(e.data_transfer().and_then(|d| d.files()));
            }>
            <div class="drop-hint">"Drop files to attach"</div>
            <header>
                <button class="icon back i-back" title="Back" on:click=move |_| state.selected.set(None)></button>
                {move || conv().map(|c| if c.is_task() {
                    let project = projects::project(state, &c).map(|p| p.name);
                    view! {
                        <div class="grow">
                            <div class="name">{c.name}</div>
                            <div class="muted small">{project}</div>
                        </div>
                    }.into_any()
                } else if c.is_channel() {
                    let n = c.members.len();
                    let guest = state.workspaces.with(|ws| ws.iter().any(|w| Some(w.id) == c.workspace_id && w.role == "guest"));
                    let id = c.id;
                    view! {
                        <div class="grow">
                            <div class="name">{with_lock(channel_label(&c))}</div>
                            <div class="muted small">
                                {format!("{n} {}", if n == 1 { "member" } else { "members" })}
                                {c.has_guests.then(|| view! { " · " <span class="shared">"Includes guests from outside your team"</span> })}
                            </div>
                        </div>
                        {(c.private && !guest).then(|| view! {
                            <button class="ghost" on:click=move |_| dialog.set(Some(Dialog::AddPeople(id)))>"Add people"</button>
                        })}
                    }.into_any()
                } else {
                    let u = other_member(&c, state.me());
                    let uid = u.id;
                    let gone = c.members.len() < 2;
                    let username = u.username.clone();
                    view! {
                        <Avatar user=u.clone() small=true/>
                        <div><div class="name">{u.display_name}</div><div class="muted small">
                            {move || if gone {
                                view! { <span>"Removed"</span> }.into_any()
                            } else if state.present.with(|p| p.contains(&uid)) {
                                view! { <span class="active-now">"Active now"</span> }.into_any()
                            } else {
                                view! { <span>"@"{username.clone()}</span> }.into_any()
                            }}
                        </div></div>
                    }.into_any()
                })}
            </header>
            <div class="messages" node_ref=list_ref on:scroll=on_scroll>
                <Show when=loading>
                    <div class="muted center">"Loading…"</div>
                </Show>
                <Show when=move || !loading() && rows().is_empty()>
                    <div class="start">
                        {move || conv().map(|c| if c.is_task() {
                            "Comments go here. Mention an AI agent to have it help.".into_any()
                        } else if c.is_channel() {
                            with_lock(format!("This is the start of {}.", channel_label(&c)))
                        } else {
                            format!("This is the start of your conversation with {}.", other_member(&c, state.me()).display_name).into_any()
                        })}
                    </div>
                </Show>
                <For each=rows key=|(m, head)| (m.key.clone(), *head, m.status as u8, m.rev) let:row>
                    <MessageRow msg=row.0 head=row.1/>
                </For>
            </div>
            <div class="typing-line">{move || typing_text(state, conv_id())}</div>
            <p class="muted center" hidden=move || !no_reply.get()>"This bot was removed. Its messages stay here."</p>
            <form class="composer" hidden=move || no_reply.get() on:submit=move |e: ev::SubmitEvent| { e.prevent_default(); submit(); }>
                {move || state.replying.with(|r| r.get(&conv_id()).cloned()).map(|r| {
                    let name = author_name(state, r.author_id);
                    view! {
                        <div class="replying">
                            <span class="muted">"Replying to "</span><strong>{name}</strong>
                            <span class="quote-text">{r.body.clone()}</span>
                            <button type="button" class="icon i-close" title="Cancel reply" on:click=move |_| state.replying.update(|m| { m.remove(&conv_id()); })></button>
                        </div>
                    }
                })}
                <UploadTray conv=Signal::derive(conv_id)/>
                {move || state.command_error.get().filter(|(c, _)| *c == conv_id()).map(|(_, e)| view! {
                    <div class="cmd-error">{e}
                        <button type="button" class="icon i-close" title="Dismiss" on:click=move |_| state.command_error.set(None)></button>
                    </div>
                })}
                {move || {
                    let list = matching_commands();
                    (!list.is_empty()).then(|| view! {
                        <div class="cmd-list">
                            {list.into_iter().map(|c| {
                                let fill = format!("/{} ", c.command);
                                view! {
                                    <button type="button" on:click=move |_| {
                                        set_draft(fill.clone());
                                        if let Some(t) = input_ref.get_untracked() { let _ = t.focus(); }
                                    }>
                                        <b>"/"{c.command}</b>" "<span class="muted">{c.description}" · "{c.bot.display_name}</span>
                                    </button>
                                }
                            }).collect_view()}
                        </div>
                    })
                }}
                {move || {
                    let list = matching_people();
                    (!list.is_empty()).then(|| view! {
                        <div class="cmd-list people-list" role="listbox" aria-label="People to mention">
                            {list.into_iter().enumerate().map(|(i, u)| {
                                let (username, bot) = (u.username.clone(), u.bot);
                                view! {
                                    <button type="button" role="option" class:on=move || picked.get() == i
                                        aria-selected=move || (picked.get() == i).to_string()
                                        on:mousedown=|e| e.prevent_default() // keep the focus in the message
                                        on:click=move |_| pick_person(&username)>
                                        <Avatar user=u.clone() small=true/>
                                        <b>"@"{u.username}</b>
                                        <span class="muted">{u.display_name}</span>
                                        {bot.then(|| view! { <span class="bot-tag">"BOT"</span> })}
                                    </button>
                                }
                            }).collect_view()}
                        </div>
                    })
                }}
                <div class="composer-row">
                <button type="button" class="icon attach i-attach" title="Attach files"
                    on:click=move |_| if let Some(f) = file_ref.get() { f.click() }></button>
                <input type="file" multiple hidden node_ref=file_ref on:change=move |_| {
                    if let Some(f) = file_ref.get_untracked() {
                        add_list(f.files());
                        f.set_value("");
                    }
                }/>
                <textarea rows="1" node_ref=input_ref
                    on:paste=move |e: ev::ClipboardEvent| {
                        let files = e.clipboard_data().and_then(|d| d.files());
                        if files.as_ref().is_some_and(|f| f.length() > 0) {
                            e.prevent_default();
                            add_list(files);
                        }
                    }
                    placeholder=move || conv().map(|c| if c.is_task() {
                        "Comment".into()
                    } else if c.is_channel() {
                        format!("Message #{}", c.name.unwrap_or_default())
                    } else {
                        format!("Message {}", other_member(&c, state.me()).display_name)
                    })
                    prop:value=draft
                    on:input=move |e| {
                        let v = event_target_value(&e);
                        if v.starts_with('/') {
                            state.load_commands(conv_id());
                        } else if !v.trim().is_empty() {
                            state.send_typing(conv_id());
                        }
                        let caret = input_ref.get_untracked().and_then(|t| t.selection_start().ok().flatten());
                        mention.set(caret.and_then(|c| mention_at(&v, c as usize)));
                        picked.set(0);
                        set_draft(v);
                        autosize();
                    }
                    on:click=move |_| mention.set(None)
                    on:keydown=move |e: ev::KeyboardEvent| {
                        let people = untrack(matching_people);
                        if !people.is_empty() && !e.is_composing() && !e.shift_key() {
                            let (n, i) = (people.len(), picked.get_untracked());
                            let handled = match e.key().as_str() {
                                "ArrowDown" => { picked.set((i + 1) % n); true }
                                "ArrowUp" => { picked.set((i + n - 1) % n); true }
                                "Enter" | "Tab" => { pick_person(&people[i.min(n - 1)].username); true }
                                "Escape" => { mention.set(None); true }
                                // The caret is leaving the name.
                                "ArrowLeft" | "ArrowRight" | "Home" | "End" => { mention.set(None); false }
                                _ => false,
                            };
                            if handled {
                                e.prevent_default();
                                e.stop_propagation();
                                return;
                            }
                        }
                        if e.key() == "Tab" && !e.shift_key() {
                            if let Some(c) = matching_commands().into_iter().next() {
                                e.prevent_default();
                                set_draft(format!("/{} ", c.command));
                            }
                        } else if e.key() == "Enter" && !e.shift_key() && !e.is_composing() {
                            e.prevent_default();
                            submit();
                        } else if e.key() == "ArrowUp" && draft().is_empty() {
                            // Edit your last message, like most chat apps.
                            let me = state.me();
                            let last = state.messages.with_untracked(|all| all.get(&conv_id())
                                .and_then(|l| l.iter().rev().find(|u| u.author_id == me && u.id.is_some()).and_then(|u| u.id)));
                            if let Some(id) = last {
                                e.prevent_default();
                                state.editing.set(Some(id));
                            }
                        } else if e.key() == "Escape" && state.replying.with_untracked(|r| r.contains_key(&conv_id())) {
                            e.stop_propagation();
                            state.replying.update(|m| { m.remove(&conv_id()); });
                        }
                    }></textarea>
                <button class="primary" disabled=move || {
                    let id = conv_id();
                    queued.get() || (draft().trim().is_empty() && !state.has_uploads(id) && !state.uploading(id))
                }>{move || if queued.get() { "Uploading…" } else { "Send" }}</button>
                </div>
            </form>
            {move || conv().filter(|c| c.is_task()).map(|c| c.id).map(|conv| view! { <projects::TaskPanel conv/> })}
        </section>
    }
}

/// The "@name" that ends at the caret (counted in UTF-16, as browsers do): the text before the @,
/// and the name so far. The @ can't follow a letter or digit, so email addresses don't count.
fn mention_at(text: &str, caret: usize) -> Option<(String, String)> {
    let units: Vec<u16> = text.encode_utf16().take(caret).collect();
    let typed = String::from_utf16(&units).ok()?;
    let (before, name) = typed.rsplit_once('@')?;
    let part = |c: char| c.is_ascii_alphanumeric() || c == '_';
    (name.chars().all(|c| part(c) || !c.is_ascii()) && !before.ends_with(part)).then(|| (before.into(), name.into()))
}

/// Quick reactions offered on hover. A full picker would cost bundle size for little gain.
const QUICK_EMOJI: [&str; 6] = ["👍", "❤️", "😂", "🎉", "😮", "🙏"];

/// Someone in your conversations or projects, and whether they're gone from all of them.
fn person(state: AppState, id: i64) -> Option<(User, bool)> {
    state.convs.with(|cs| {
        let find = |gone: bool| cs.iter().flat_map(|c| if gone { &c.former_members } else { &c.members }).find(|u| u.id == id);
        // Someone may comment on an open task before its list of members is loaded again.
        let in_projects = || state.projects.with(|ps| ps.iter().flat_map(|p| &p.bots).find(|u| u.id == id).cloned())
            .or_else(|| state.people.with(|p| p.1.iter().find(|u| u.id == id).cloned()));
        find(false).cloned().or_else(in_projects).map(|u| (u, false)).or_else(|| find(true).map(|u| (u.clone(), true)))
    })
}

pub fn author_name(state: AppState, id: i64) -> String {
    person(state, id).map_or_else(|| "Someone".into(), |p| p.0.display_name)
}

/// "Alice is typing…", "Alice and Bob are typing…", "Several people are typing…".
fn typing_text(state: AppState, conv: i64) -> String {
    let ids: Vec<i64> = state.typing.with(|t| t.get(&conv).map(|l| l.iter().map(|(u, _)| *u).collect()).unwrap_or_default());
    match ids.as_slice() {
        [] => String::new(),
        [a] => format!("{} is typing…", author_name(state, *a)),
        [a, b] => format!("{} and {} are typing…", author_name(state, *a), author_name(state, *b)),
        _ => "Several people are typing…".into(),
    }
}

#[component]
fn MessageRow(msg: UiMessage, head: bool) -> impl IntoView {
    let state = expect_context::<AppState>();
    let author_id = msg.author_id;
    // Reactive, so name and avatar changes show up on messages already on screen.
    let author = Memo::new(move |_| person(state, author_id));
    let me = state.me();
    let mine = msg.author_id == me;
    let key = msg.key.clone();
    let id = msg.id;
    let conv = state.selected.get_untracked().unwrap_or(0);
    // Workspace owners can delete anything in their channels.
    let owner = state.convs.with_untracked(|cs| cs.iter().find(|c| c.id == conv).and_then(|c| c.workspace_id))
        .is_some_and(|w| state.workspaces.with_untracked(|ws| ws.iter().any(|x| x.id == w && x.role == "owner")));
    let editing = move || id.is_some() && state.editing.get() == id;
    let picking = RwSignal::new(false);
    let confirming = RwSignal::new(false);
    let quote = msg.reply_to.clone();
    let reactions = msg.reactions.clone();
    let body = msg.body.clone();
    // An agent's progress: its text and state change in place.
    let work = msg.work.clone().zip(id);
    let progress = work.is_some();
    let live = Memo::new(move |_| progress.then(|| state.messages.with(|all| {
        all.get(&conv)?.iter().find(|u| u.id == id).map(|u| u.body.clone())
    })).flatten());
    view! {
        <div class="msg" class:head=head class:mine=mine class:pending=msg.status == Status::Pending
            class:failed=msg.status == Status::Failed class:flash=move || id.is_some() && state.highlight.get() == id
            id=id.map(|i| format!("m{i}")) tabindex=id.map(|_| "0")>
            {head.then(|| move || author.get().map(|p| view! { <Avatar user=p.0/> }))}
            <div class="msg-body">
                {head.then(|| view! {
                    <div class="msg-meta">
                        <span class="name">{move || author.get().map(|p| p.0.display_name)}</span>
                        <span class="bot-tag" hidden=move || !author.get().is_some_and(|p| p.0.bot)>"BOT"</span>
                        <span class="muted small">{move || author.get().filter(|p| p.1).map(|p| if p.0.bot { "(removed)" } else { "(left)" })}</span>
                        <span class="when">{time_hm(&msg.created_at)}</span>
                    </div>
                })}
                {quote.map(|q| {
                    let qid = q.id;
                    view! {
                        <button class="quote" on:click=move |_| state.jump_to(conv, qid)>
                            <span class="name">{author_name(state, q.author_id)}</span>
                            <span class="quote-text">{if q.deleted { "Original message deleted".to_string() } else { q.body.clone() }}</span>
                        </button>
                    }
                })}
                <Show when=editing fallback={
                    let body = body.clone();
                    let edited = msg.edited;
                    move || if progress {
                        view! { <div class="text muted">{move || live.get()}</div> }.into_any()
                    } else { (!body.is_empty()).then(|| view! {
                        <div class="text">{linkify(state, &body)}{edited.then(|| view! { <span class="edited">" (edited)"</span> })}</div>
                    }).into_any() }
                }>
                    <MessageEditor conv id=id.unwrap_or(0) body=body.clone()/>
                </Show>
                {work.map(|(w, id)| view! { <agents::Work conv id start=w/> })}
                {(!msg.attachments.is_empty()).then(|| view! { <Attachments list=msg.attachments.clone()/> })}
                {msg.preview.clone().map(|p| view! { <LinkPreview p id=id.filter(|_| mine)/> })}
                {(!reactions.is_empty()).then(|| view! {
                    <div class="reactions">
                        {reactions.into_iter().map(|r| {
                            let emoji = r.emoji.clone();
                            let names = r.user_ids.iter().map(|u| author_name(state, *u)).collect::<Vec<_>>().join(", ");
                            view! {
                                <button class="reaction" class:mine=r.user_ids.contains(&me) title=names
                                    on:click=move |_| if let Some(i) = id { state.toggle_reaction(conv, i, emoji.clone()) }>
                                    {r.emoji.clone()} <span>{r.user_ids.len()}</span>
                                </button>
                            }
                        }).collect_view()}
                    </div>
                })}
                {(msg.status == Status::Failed).then(|| {
                    let key = key.clone();
                    view! {
                        <button class="retry" on:click=move |_| {
                            if let Some(c) = state.selected.get_untracked() { state.retry(c, key.clone()) }
                        }>"Not sent. Retry"</button>
                    }
                })}
            </div>
            {id.map(|i| {
                let snippet = msg.body.chars().take(200).collect::<String>();
                view! {
                    <div class="msg-actions" class:open=move || picking.get() || confirming.get()>
                        <Show when=move || picking.get()>
                            <div class="picker">
                                {QUICK_EMOJI.iter().map(|e| view! {
                                    <button title=*e on:click=move |_| { picking.set(false); state.toggle_reaction(conv, i, e.to_string()) }>{*e}</button>
                                }).collect_view()}
                            </div>
                        </Show>
                        <Show when=move || confirming.get() fallback=move || {
                            let snippet = snippet.clone();
                            view! {
                                <button class="icon i-react" title="React" on:click=move |_| picking.update(|p| *p = !*p)></button>
                                <button class="icon i-reply" title="Reply" on:click=move |_| {
                                    state.replying.update(|r| { r.insert(conv, api::ReplyRef { id: i, author_id, body: snippet.clone(), deleted: false }); });
                                    if let Some(t) = document().query_selector(".composer textarea").ok().flatten() {
                                        let _ = t.unchecked_into::<web_sys::HtmlElement>().focus();
                                    }
                                }></button>
                                <button class="icon i-board" title="Make a task" hidden=move || state.projects.with(Vec::is_empty)
                                    on:click=move |_| state.dialog.set(projects::from_message(state, conv, i).map(Dialog::NewTask))></button>
                                {mine.then(|| view! {
                                    <button class="icon i-edit" title="Edit" on:click=move |_| state.editing.set(Some(i))></button>
                                })}
                                {(mine || owner).then(|| view! {
                                    <button class="icon i-delete" title="Delete" on:click=move |_| confirming.set(true)></button>
                                })}
                            }
                        }>
                            <span class="small">"Delete message?"</span>
                            <button class="danger-link" on:click=move |_| state.delete(conv, i)>"Delete"</button>
                            <button class="link small" on:click=move |_| confirming.set(false)>"Cancel"</button>
                        </Show>
                    </div>
                }
            })}
        </div>
    }
}

/// Inline editor: Enter saves, Esc cancels.
#[component]
fn MessageEditor(conv: i64, id: i64, body: String) -> impl IntoView {
    let state = expect_context::<AppState>();
    let text = RwSignal::new(body.clone());
    let input = NodeRef::<html::Textarea>::new();
    Effect::new(move |_| {
        if let Some(t) = input.get() {
            let _ = t.focus();
            let n = t.value().len() as u32;
            let _ = t.set_selection_range(n, n);
        }
    });
    let save = move || {
        let v = text.get_untracked().trim().to_string();
        if v.is_empty() || v == body {
            state.editing.set(None);
        } else {
            state.edit(conv, id, v);
        }
    };
    view! {
        <div class="editor">
            <textarea node_ref=input rows="2" prop:value=text on:input=move |e| text.set(event_target_value(&e))
                on:keydown=move |e: ev::KeyboardEvent| {
                    if e.key() == "Enter" && !e.shift_key() && !e.is_composing() {
                        e.prevent_default();
                        save();
                    } else if e.key() == "Escape" {
                        e.stop_propagation();
                        state.editing.set(None);
                    }
                }></textarea>
            <div class="muted small">"Enter to save · Esc to cancel"</div>
        </div>
    }
}

/// Message text with its web links made clickable. The server finds the link to preview the same
/// way (server/internal/preview).
pub fn linkify(state: AppState, body: &str) -> Vec<AnyView> {
    let mut out = vec![];
    let (mut rest, mut from) = (body, 0);
    while let Some(at) = rest[from..].find("http").map(|i| i + from) {
        let tail = &rest[at..];
        let end = tail.find(|c: char| c.is_whitespace() || "<>\"`".contains(c)).unwrap_or(tail.len());
        let mut url = &tail[..end];
        while let Some(c) = url.chars().last().filter(|c| ".,;:!?'*_".contains(*c) || *c == ')' && !url.contains('(')) {
            url = &url[..url.len() - c.len_utf8()];
        }
        if !url.strip_prefix("https://").or(url.strip_prefix("http://")).is_some_and(|host| !host.is_empty()) {
            from = at + 4;
            continue;
        }
        projects::link_refs(state, &rest[..at], &mut out);
        out.push(view! { <a href=url.to_string() target="_blank" rel="noopener noreferrer">{url.to_string()}</a> }.into_any());
        rest = &tail[url.len()..];
        from = 0;
    }
    projects::link_refs(state, rest, &mut out);
    out
}

/// A size that fits in the chat, for reserving an image's space before it loads.
fn image_size(w: Option<u32>, h: Option<u32>) -> String {
    let (w, h) = (w.unwrap_or(1) as f64, h.unwrap_or(1) as f64);
    let k = (360.0 / w).min(280.0 / h).min(1.0);
    format!("width:{}px;height:{}px", (w * k).round().max(40.0) as u32, (h * k).round().max(40.0) as u32)
}

/// Where a message's link leads: just the picture for a GIF, otherwise a card. `id` is the message,
/// if its preview can be removed.
#[component]
fn LinkPreview(p: api::Preview, id: Option<i64>) -> impl IntoView {
    let state = expect_context::<AppState>();
    let size = image_size(p.width, p.height);
    let image = p.image_url.map(|u| view! { <img src=api::abs(&u) alt=p.title.clone() style=size loading="lazy"/> });
    view! {
        <div class="preview">
            <a href=p.url target="_blank" rel="noopener noreferrer" class:card=!p.image_only>
                {(!p.image_only).then(|| view! {
                    <span class="muted small">{p.site}</span>
                    <span class="preview-title">{p.title}</span>
                    <span class="preview-text muted">{p.description}</span>
                })}
                {image}
            </a>
            {id.map(|i| view! {
                <button class="icon i-close" title="Remove preview" on:click=move |_| state.delete_preview(i)></button>
            })}
        </div>
    }
}

/// Images (sized up front so nothing jumps when they load) and file cards.
#[component]
fn Attachments(list: Vec<Attachment>) -> impl IntoView {
    let state = expect_context::<AppState>();
    let (images, files): (Vec<_>, Vec<_>) = list.into_iter().partition(|a| a.is_image());
    view! {
        <div class="attachments">
            {images.into_iter().map(|a| {
                let style = image_size(a.width, a.height);
                let src = api::abs(a.thumb_url.as_deref().unwrap_or(&a.url));
                let name = a.name.clone();
                let title = a.name.clone();
                view! {
                    <button class="image" title=title on:click=move |_| state.lightbox.set(Some(a.clone()))>
                        <img src=src alt=name style=style loading="lazy"/>
                    </button>
                }
            }).collect_view()}
            {files.into_iter().map(|a| view! {
                <a class="file" href=api::abs(&a.url) target="_blank" rel="noopener" download=a.name.clone()>
                    <span class="file-icon i-file"></span>
                    <span class="file-text">
                        <span class="file-name">{a.name.clone()}</span>
                        <span class="muted small">{api::human_size(a.size)}</span>
                    </span>
                </a>
            }).collect_view()}
        </div>
    }
}

/// Files attached in the composer: preview, progress, errors, and a remove button.
#[component]
fn UploadTray(conv: Signal<i64>) -> impl IntoView {
    let state = expect_context::<AppState>();
    let items = move || state.uploads.with(|u| u.get(&conv.get()).cloned().unwrap_or_default());
    view! {
        <Show when=move || !items().is_empty()>
            <div class="tray">
                <For each=items key=|u| (u.id, u.done.is_some(), u.error.clone(), (u.progress * 20.0) as u32) let:u>
                    {
                        let id = u.id;
                        let pct = format!("width:{}%", (u.progress * 100.0).round() as u32);
                        view! {
                            <div class="chip" class:failed=u.error.is_some() class:done=u.done.is_some()>
                                {match u.preview.clone() {
                                    Some(p) => view! { <img src=p alt=""/> }.into_any(),
                                    None => view! { <span class="file-icon i-file"></span> }.into_any(),
                                }}
                                <span class="chip-text">
                                    <span class="file-name">{u.name.clone()}</span>
                                    {match (u.error.clone(), u.done.clone()) {
                                        (Some(e), _) => view! { <span class="error small">{e}</span> }.into_any(),
                                        (None, Some(a)) => view! { <span class="muted small">{api::human_size(a.size)}</span> }.into_any(),
                                        (None, None) => view! { <span class="bar"><span style=pct></span></span> }.into_any(),
                                    }}
                                </span>
                                <button type="button" class="icon i-close" title="Remove"
                                    on:click=move |_| state.remove_upload(conv.get_untracked(), id)></button>
                            </div>
                        }
                    }
                </For>
            </div>
        </Show>
    }
}

/// Full-size image viewer; click outside or press Esc to close.
#[component]
fn Lightbox() -> impl IntoView {
    let state = expect_context::<AppState>();
    move || {
        state.lightbox.get().map(|a| {
            let url = api::abs(&a.url);
            view! {
                <div class="lightbox" on:click=move |_| state.lightbox.set(None)>
                    <img src=url.clone() alt=a.name.clone() on:click=|e| e.stop_propagation()/>
                    <div class="lightbox-bar" on:click=|e| e.stop_propagation()>
                        <span class="file-name">{a.name.clone()}</span>
                        <span class="muted">{api::human_size(a.size)}</span>
                        <a class="ghost" href=url target="_blank" rel="noopener" download=a.name.clone()>"Download"</a>
                        <button class="icon i-close" title="Close" on:click=move |_| state.lightbox.set(None)></button>
                    </div>
                </div>
            }
        })
    }
}

/// One row in the Ctrl+K switcher.
#[derive(Clone, PartialEq)]
enum Pick {
    Conv { id: i64, label: String, sub: String, user: Option<User> },
    Person(User),
    /// Search message text for the query.
    Search(String),
}

/// Ctrl+K: jump to a channel or chat, or start a DM with anyone.
#[component]
fn Switcher(open: RwSignal<bool>) -> impl IntoView {
    let state = expect_context::<AppState>();
    let query = RwSignal::new(String::new());
    let people = RwSignal::new(Vec::<User>::new());
    let cursor = RwSignal::new(0usize);
    let input_ref = NodeRef::<html::Input>::new();
    let seq = StoredValue::new(0u32);
    // A people lookup is in flight; Enter pressed meanwhile waits for it, so a fast
    // "name + Enter" opens the person rather than the search row.
    let pending = RwSignal::new(false);
    let enter_queued = RwSignal::new(false);

    Effect::new(move |_| {
        if let Some(i) = input_ref.get() {
            let _ = i.focus();
        }
    });

    // Local matches first (instant), then people from the server.
    let results = Memo::new(move |_| {
        let q = query.get().trim().to_lowercase();
        let me = state.me();
        let ws_names: std::collections::HashMap<i64, String> =
            state.workspaces.with(|ws| ws.iter().map(|w| (w.id, w.name.clone())).collect());
        let mut out: Vec<Pick> = vec![];
        let mut dm_with: Vec<i64> = vec![];
        for id in state.sidebar_order() {
            let Some(c) = state.convs.with(|cs| cs.iter().find(|c| c.id == id).cloned()) else { continue };
            let pick = if c.is_channel() {
                let name = c.name.clone().unwrap_or_default();
                let ws = c.workspace_id.and_then(|w| ws_names.get(&w).cloned()).unwrap_or_default();
                (name.contains(&q) || ws.to_lowercase().contains(&q))
                    .then(|| Pick::Conv { id, label: channel_label(&c), sub: ws, user: None })
            } else {
                let u = other_member(&c, me);
                dm_with.push(u.id);
                (u.username.contains(&q) || u.display_name.to_lowercase().contains(&q)).then(|| Pick::Conv {
                    id,
                    label: u.display_name.clone(),
                    sub: format!("@{}", u.username),
                    user: Some(u),
                })
            };
            out.extend(pick);
        }
        out.truncate(8);
        out.extend(people.get().into_iter().filter(|u| !dm_with.contains(&u.id)).map(Pick::Person));
        if !q.is_empty() {
            out.push(Pick::Search(query.get().trim().to_string()));
        }
        out
    });

    let search = move |q: String| {
        query.set(q.clone());
        cursor.set(0);
        let Some(token) = state.token() else { return };
        seq.update_value(|s| *s += 1);
        let my = seq.get_value();
        pending.set(!q.trim().is_empty());
        spawn_local(async move {
            let users = if q.trim().is_empty() { Ok(vec![]) } else { api::search_users(&token, q.trim()).await };
            // Ignore out-of-order responses.
            if seq.try_get_value() == Some(my) {
                people.set(users.unwrap_or_default());
                pending.set(false);
            }
        });
    };
    let choose = move |p: Pick| {
        enter_queued.set(false);
        open.set(false);
        match p {
            Pick::Conv { id, .. } => state.select(id),
            Pick::Person(u) => state.open_dm(u.username),
            Pick::Search(q) => state.dialog.set(Some(Dialog::Search(q))),
        }
    };

    Effect::new(move |_| {
        if enter_queued.get() && !pending.get() {
            if let Some(p) = results.with_untracked(|r| r.get(cursor.get_untracked()).cloned()) {
                choose(p);
            }
        }
    });

    view! {
        <div class="overlay" on:click=move |_| open.set(false)>
            <div class="switcher" on:click=|e| e.stop_propagation()>
                <input node_ref=input_ref placeholder="Jump to a channel or person…" prop:value=query
                    on:input=move |e| search(event_target_value(&e))
                    on:keydown=move |e: ev::KeyboardEvent| {
                        let n = results.with(Vec::len);
                        match e.key().as_str() {
                            "ArrowDown" if n > 0 => { e.prevent_default(); cursor.update(|c| *c = (*c + 1) % n); }
                            "ArrowUp" if n > 0 => { e.prevent_default(); cursor.update(|c| *c = (*c + n - 1) % n); }
                            "Enter" => {
                                e.prevent_default();
                                let pick = results.with(|r| r.get(cursor.get_untracked()).cloned());
                                if pending.get_untracked() && matches!(pick, Some(Pick::Search(_))) {
                                    enter_queued.set(true);
                                } else if let Some(p) = pick { choose(p) }
                            }
                            _ => {}
                        }
                    } />
                <ul>
                    {move || results.get().into_iter().enumerate().map(|(i, p)| {
                        let p2 = p.clone();
                        let (avatar, label, sub) = match p {
                            Pick::Conv { label, sub, user, .. } => (user, label, sub),
                            Pick::Person(u) => (Some(u.clone()), u.display_name.clone(), format!("@{} · new message", u.username)),
                            Pick::Search(q) => (None, format!("Search messages for “{q}”"), "Ctrl Shift F".into()),
                        };
                        // Channels show their # or lock in the avatar's place.
                        let (glyph, mark, label) = if matches!(p2, Pick::Search(_)) {
                            ("hash i-search", "", label)
                        } else if avatar.is_some() {
                            ("", "", label)
                        } else if let Some(name) = label.strip_prefix("# ") {
                            ("hash", "#", name.to_string())
                        } else {
                            ("hash i-lock", "", label.trim_start_matches("🔒 ").to_string())
                        };
                        view! {
                            <li class:active=move || cursor.get() == i on:mouseenter=move |_| cursor.set(i)
                                on:click=move |_| choose(p2.clone())>
                                {match avatar {
                                    Some(u) => view! { <Avatar user=u small=true/> }.into_any(),
                                    None => view! { <span class=glyph>{mark}</span> }.into_any(),
                                }}
                                <span class="name">{label}</span>
                                <span class="muted">{sub}</span>
                            </li>
                        }
                    }).collect_view()}
                </ul>
                <Show when=move || results.with(Vec::is_empty)>
                    <p class="muted pad">{move || if query.with(|q| q.trim().is_empty()) { "Type a name" } else { "No matches" }}</p>
                </Show>
            </div>
        </div>
    }
}
