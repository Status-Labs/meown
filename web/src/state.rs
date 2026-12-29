//! App state, the live event socket, and actions (optimistic send, catch-up).

use std::collections::{BTreeMap, HashMap, HashSet};
use std::time::Duration;

use leptos::prelude::*;
use leptos::task::spawn_local;
use serde::{Deserialize, Serialize};
use wasm_bindgen::{closure::Closure, JsCast};
use web_sys::{MessageEvent, WebSocket};

use crate::api::{self, ApiError, Attachment, CommandInfo, Conversation, Message, Project, Reaction, ReplyRef, Session, Task, User, Workspace};

/// How long a "typing" signal lasts without a refresh.
const TYPING_MS: f64 = 6000.0;

/// The server's per-file limit, checked here first so the user hears about it at once.
pub const MAX_FILE_BYTES: f64 = 25.0 * 1024.0 * 1024.0;
pub const MAX_FILES: usize = 10;

/// A file being uploaded from the composer, before the message is sent.
#[derive(Clone, Debug, PartialEq)]
pub struct Upload {
    pub id: u32,
    pub name: String,
    /// Local object URL for image previews while uploading.
    pub preview: Option<String>,
    pub progress: f64,
    pub done: Option<Attachment>,
    pub error: Option<String>,
}

const SESSION_KEY: &str = "meown.session";
/// What was on screen last time, so the app opens instantly; refreshed from the server right after.
const CACHE_KEY: &str = "meown.cache";
const CACHE_CONVS: usize = 20;
const CACHE_MESSAGES: usize = 50;

#[derive(Serialize, Deserialize)]
struct Cache {
    user_id: i64,
    selected: Option<i64>,
    convs: Vec<Conversation>,
    workspaces: Vec<Workspace>,
    messages: Vec<(i64, Vec<UiMessage>)>,
}

#[derive(Clone, Copy, Debug, PartialEq, Serialize, Deserialize)]
pub enum Status {
    Sent,
    Pending,
    Failed,
}

/// A message as shown in the UI: either confirmed by the server or still pending.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct UiMessage {
    /// Stable across pending -> sent, so the row isn't replaced.
    pub key: String,
    pub id: Option<i64>,
    pub author_id: i64,
    pub body: String,
    pub created_at: String,
    pub status: Status,
    pub attachments: Vec<Attachment>,
    pub edited: bool,
    pub reply_to: Option<ReplyRef>,
    pub reactions: Vec<Reaction>,
    #[serde(default)]
    pub preview: Option<api::Preview>,
    #[serde(default)]
    pub work: Option<api::Work>,
    /// Bumped on every change, so the row re-renders.
    pub rev: u32,
}

impl UiMessage {
    fn from_server(m: &Message) -> Self {
        UiMessage {
            key: m.client_id.clone().unwrap_or_else(|| format!("id{}", m.id)),
            id: Some(m.id),
            author_id: m.author_id,
            body: m.body.clone(),
            created_at: m.created_at.clone(),
            status: Status::Sent,
            attachments: m.attachments.clone(),
            edited: m.edited_at.is_some(),
            reply_to: m.reply_to.clone(),
            reactions: m.reactions.clone(),
            preview: m.preview.clone(),
            work: m.work.clone(),
            rev: 0,
        }
    }

    /// Takes the server's current content (after an edit or reaction).
    fn update_from(&mut self, m: &Message) {
        self.body = m.body.clone();
        // An agent's progress changes often. Its row follows that by itself, so it isn't rendered
        // again, which would close the steps someone is reading.
        let progress = self.work.is_some() && m.work.is_some() && self.reactions == m.reactions && self.preview == m.preview;
        self.work = m.work.clone();
        if progress {
            return;
        }
        self.edited = m.edited_at.is_some();
        self.reply_to = m.reply_to.clone();
        self.reactions = m.reactions.clone();
        self.attachments = m.attachments.clone();
        self.preview = m.preview.clone();
        self.rev += 1;
    }
}

#[derive(Clone, Copy)]
pub struct AppState {
    pub session: RwSignal<Option<Session>>,
    pub convs: RwSignal<Vec<Conversation>>,
    pub workspaces: RwSignal<Vec<Workspace>>,
    /// Invite code from an /invite/<code> link, waiting for the user to accept.
    pub pending_invite: RwSignal<Option<String>>,
    pub selected: RwSignal<Option<i64>>,
    pub messages: RwSignal<HashMap<i64, Vec<UiMessage>>>,
    pub has_older: RwSignal<HashMap<i64, bool>>,
    pub unread: RwSignal<HashMap<i64, u32>>,
    pub drafts: RwSignal<HashMap<i64, String>>,
    pub online: RwSignal<bool>,
    /// The open modal dialog, if any.
    pub dialog: RwSignal<Option<crate::dialogs::Dialog>>,
    /// Files being attached in each conversation's composer.
    pub uploads: RwSignal<HashMap<i64, Vec<Upload>>>,
    /// The image open in the full-size viewer.
    pub lightbox: RwSignal<Option<Attachment>>,
    /// The message each conversation's composer is replying to.
    pub replying: RwSignal<HashMap<i64, ReplyRef>>,
    /// The message being edited in place.
    pub editing: RwSignal<Option<i64>>,
    /// Who is typing where: conversation -> (user, expiry in ms since epoch).
    pub typing: RwSignal<HashMap<i64, Vec<(i64, f64)>>>,
    /// Contacts with the app open right now.
    pub present: RwSignal<HashSet<i64>>,
    /// Conversations showing an older window (after a jump) with newer messages still to load.
    pub has_newer: RwSignal<HashMap<i64, bool>>,
    /// A message to scroll to and flash (from search).
    pub highlight: RwSignal<Option<i64>>,
    /// Slash commands of one conversation (id 0: none loaded), loaded when the user types "/".
    pub commands: RwSignal<(i64, Vec<CommandInfo>)>,
    /// A failed slash command, shown above the composer: (conversation, message).
    pub command_error: RwSignal<Option<(i64, String)>>,
    pub projects: RwSignal<Vec<Project>>,
    /// The project whose board is open, also behind an open task.
    pub board: RwSignal<Option<i64>>,
    /// Tasks of the projects opened so far, in board order.
    pub tasks: RwSignal<HashMap<i64, Vec<Task>>>,
    /// Owners and members of one workspace, who tasks can be given to.
    pub people: RwSignal<(i64, Vec<User>)>,
    /// What agents did, by task and step, for the tasks opened so far.
    pub steps: RwSignal<HashMap<i64, BTreeMap<i32, api::Step>>>,
    read_sent: StoredValue<HashMap<i64, i64>>,
    /// Conversations whose messages came from the cache and still need a server sync.
    stale: StoredValue<HashSet<i64>>,
    typing_sent: StoredValue<HashMap<i64, f64>>,
    xhrs: StoredValue<HashMap<u32, web_sys::XmlHttpRequest>, LocalStorage>,
    next_upload: StoredValue<u32>,
    socket: StoredValue<Option<WebSocket>, LocalStorage>,
}

fn storage() -> Option<web_sys::Storage> {
    window().local_storage().ok().flatten()
}

pub fn now_iso() -> String {
    js_sys::Date::new_0().to_iso_string().into()
}

fn new_client_id() -> String {
    window().crypto().ok().map(|c| c.random_uuid()).unwrap_or_else(|| format!("{}", js_sys::Math::random()))
}

impl AppState {
    pub fn new() -> Self {
        let saved = storage()
            .and_then(|s| s.get_item(SESSION_KEY).ok().flatten())
            .and_then(|s| serde_json::from_str::<Session>(&s).ok());
        // /invite/<code> links: remember the code. The URL keeps it until the user is signed in,
        // so a refresh on the sign-up screen doesn't lose the invite.
        let path = window().location().pathname().unwrap_or_default();
        let invite = path.strip_prefix("/invite/").filter(|c| !c.is_empty()).map(str::to_string);
        let state = AppState {
            session: RwSignal::new(saved),
            convs: RwSignal::new(vec![]),
            workspaces: RwSignal::new(vec![]),
            pending_invite: RwSignal::new(invite),
            selected: RwSignal::new(None),
            messages: RwSignal::new(HashMap::new()),
            has_older: RwSignal::new(HashMap::new()),
            unread: RwSignal::new(HashMap::new()),
            drafts: RwSignal::new(HashMap::new()),
            online: RwSignal::new(false),
            dialog: RwSignal::new(None),
            uploads: RwSignal::new(HashMap::new()),
            lightbox: RwSignal::new(None),
            replying: RwSignal::new(HashMap::new()),
            editing: RwSignal::new(None),
            typing: RwSignal::new(HashMap::new()),
            present: RwSignal::new(HashSet::new()),
            has_newer: RwSignal::new(HashMap::new()),
            highlight: RwSignal::new(None),
            commands: RwSignal::new((0, vec![])),
            command_error: RwSignal::new(None),
            projects: RwSignal::new(vec![]),
            board: RwSignal::new(None),
            tasks: RwSignal::new(HashMap::new()),
            people: RwSignal::new((0, vec![])),
            steps: RwSignal::new(HashMap::new()),
            read_sent: StoredValue::new(HashMap::new()),
            stale: StoredValue::new(HashSet::new()),
            typing_sent: StoredValue::new(HashMap::new()),
            xhrs: StoredValue::new_local(HashMap::new()),
            next_upload: StoredValue::new(0),
            socket: StoredValue::new_local(None),
        };
        if state.session.get_untracked().is_some() {
            state.load_cache();
            state.start();
        }
        state.keep_cache();
        state
    }

    /// Shows the cached conversations and messages immediately.
    fn load_cache(&self) {
        let Some(c) = storage()
            .and_then(|s| s.get_item(CACHE_KEY).ok().flatten())
            .and_then(|s| serde_json::from_str::<Cache>(&s).ok())
            .filter(|c| c.user_id == self.me())
        else {
            return;
        };
        self.stale.set_value(c.messages.iter().map(|(id, _)| *id).collect());
        self.has_older.set(c.messages.iter().map(|(id, l)| (*id, l.len() >= CACHE_MESSAGES)).collect());
        self.messages.set(c.messages.into_iter().collect());
        self.workspaces.set(c.workspaces);
        self.convs.set(c.convs);
        if let Some(sel) = c.selected {
            self.select(sel);
        }
    }

    /// Saves a snapshot within a second of a change, at most once a second. (Throttled, not
    /// debounced: in a busy channel a debounce would keep postponing the save forever.)
    fn keep_cache(&self) {
        let s = *self;
        let pending = StoredValue::new(false);
        Effect::new(move |_| {
            s.convs.track();
            s.messages.track();
            s.selected.track();
            if pending.get_value() {
                return;
            }
            pending.set_value(true);
            set_timeout(
                move || {
                    pending.try_set_value(false);
                    s.save_cache();
                },
                Duration::from_millis(1000),
            );
        });
    }

    fn save_cache(&self) {
        let Some(user_id) = self.session.try_with_untracked(|s| s.as_ref().map(|s| s.user.id)).flatten() else { return };
        let convs = self.convs.get_untracked();
        let keep: Vec<i64> = convs.iter().take(CACHE_CONVS).map(|c| c.id).collect();
        let messages = self.messages.with_untracked(|all| {
            keep.iter()
                .filter(|id| !self.has_newer.with_untracked(|h| h.contains_key(id)))
                .filter_map(|id| all.get(id).map(|l| {
                    let mut sent: Vec<UiMessage> = l.iter().filter(|u| u.status == Status::Sent).cloned().collect();
                    // An agent may have finished by the time this is read, so only the server says it's working.
                    sent.iter_mut().filter_map(|u| u.work.as_mut()).filter(|w| w.active()).for_each(|w| w.state = "unknown".into());
                    (*id, sent[sent.len().saturating_sub(CACHE_MESSAGES)..].to_vec())
                }))
                .collect()
        });
        let cache = Cache {
            user_id,
            selected: self.selected.get_untracked(),
            convs,
            workspaces: self.workspaces.get_untracked(),
            messages,
        };
        if let (Some(st), Ok(json)) = (storage(), serde_json::to_string(&cache)) {
            // Over quota: drop the cache rather than fail.
            if st.set_item(CACHE_KEY, &json).is_err() {
                let _ = st.remove_item(CACHE_KEY);
            }
        }
    }

    pub fn token(&self) -> Option<String> {
        self.session.with_untracked(|s| s.as_ref().map(|s| s.token.clone()))
    }

    pub fn me(&self) -> i64 {
        self.session.with_untracked(|s| s.as_ref().map(|s| s.user.id).unwrap_or(0))
    }

    pub fn sign_in(&self, session: Session) {
        if let Some(s) = storage() {
            let _ = s.set_item(SESSION_KEY, &serde_json::to_string(&session).unwrap_or_default());
        }
        self.session.set(Some(session));
        if can_notify() && web_sys::Notification::permission() == web_sys::NotificationPermission::Default {
            let _ = web_sys::Notification::request_permission();
        }
        self.start();
    }

    pub fn sign_out(&self) {
        if let Some(token) = self.token() {
            spawn_local(async move { api::logout(&token).await });
        }
        self.reset();
    }

    fn reset(&self) {
        if let Some(s) = storage() {
            let _ = s.remove_item(SESSION_KEY);
            let _ = s.remove_item(CACHE_KEY);
        }
        self.stale.set_value(HashSet::new());
        self.session.set(None);
        if let Some(ws) = self.socket.get_value() {
            let _ = ws.close();
        }
        self.socket.set_value(None);
        self.convs.set(vec![]);
        self.workspaces.set(vec![]);
        self.selected.set(None);
        self.projects.set(vec![]);
        self.board.set(None);
        self.tasks.set(HashMap::new());
        self.people.set((0, vec![]));
        self.steps.set(HashMap::new());
        self.dialog.set(None);
        self.messages.set(HashMap::new());
        self.has_older.set(HashMap::new());
        self.unread.set(HashMap::new());
        self.drafts.set(HashMap::new());
        self.xhrs.update_value(|x| x.drain().for_each(|(_, r)| drop(r.abort())));
        self.uploads.set(HashMap::new());
        self.lightbox.set(None);
        self.replying.set(HashMap::new());
        self.editing.set(None);
        self.typing.set(HashMap::new());
        self.present.set(HashSet::new());
        self.has_newer.set(HashMap::new());
        self.highlight.set(None);
        self.read_sent.set_value(HashMap::new());
    }

    /// Handles an API error; returns true if it was handled (session expired).
    fn handle_err(&self, e: &ApiError) -> bool {
        if matches!(e, ApiError::Unauthorized) {
            self.reset();
            return true;
        }
        false
    }

    fn start(&self) {
        self.refresh_convs();
        self.refresh_projects();
        self.refresh_presence();
        self.connect(0);
    }

    fn refresh_presence(&self) {
        let Some(token) = self.token() else { return };
        let s = *self;
        spawn_local(async move {
            if let Ok(ids) = api::presence(&token).await {
                s.present.set(ids.into_iter().collect());
            }
        });
    }

    pub fn refresh_convs(&self) {
        let Some(token) = self.token() else { return };
        let s = *self;
        spawn_local(async move {
            let (convs, wss) = (api::conversations(&token).await, api::workspaces(&token).await);
            match (convs, wss) {
                (Ok(mut c), Ok(w)) => {
                    let selected = s.selected.get_untracked();
                    // An open task you don't follow isn't in the list.
                    if !c.iter().any(|c| Some(c.id) == selected) {
                        c.extend(s.convs.with_untracked(|cs| cs.iter().find(|c| Some(c.id) == selected && c.is_task()).cloned()));
                    }
                    s.unread.set(
                        c.iter()
                            .filter(|c| Some(c.id) != selected)
                            .filter_map(|c| c.unread_count.filter(|n| *n > 0).map(|n| (c.id, n)))
                            .collect(),
                    );
                    s.workspaces.set(w);
                    s.convs.set(c);
                    if let Some(id) = selected {
                        s.mark_read(id);
                    }
                }
                (Err(e), _) | (_, Err(e)) => {
                    s.handle_err(&e);
                }
            }
        });
    }

    /// Adds or replaces a conversation, keeping its place in the list.
    pub fn upsert_conv(&self, c: Conversation) {
        // Members may have changed (a bot added or removed): reload commands when next needed.
        self.commands.update_untracked(|m| if m.0 == c.id { m.0 = 0 });
        let mut added = false;
        self.convs.update(|cs| match cs.iter_mut().find(|x| x.id == c.id) {
            Some(x) => *x = c,
            None => {
                added = true;
                cs.insert(0, c);
            }
        });
        // New people may be in it; we only hear presence changes from existing contacts.
        if added {
            self.refresh_presence();
        }
    }

    pub fn upsert_workspace(&self, w: Workspace) {
        self.workspaces.update(|ws| match ws.iter_mut().find(|x| x.id == w.id) {
            Some(x) => *x = w,
            None => {
                ws.push(w);
                ws.sort_by(|a, b| a.name.to_lowercase().cmp(&b.name.to_lowercase()));
            }
        });
    }

    /// Forgets a workspace we left or were removed from, and its channels.
    fn drop_workspace(&self, id: i64) {
        let gone: Vec<i64> = self.convs.with_untracked(|cs| {
            cs.iter().filter(|c| c.workspace_id == Some(id)).map(|c| c.id).collect()
        });
        self.workspaces.update(|ws| ws.retain(|w| w.id != id));
        if self.board.get_untracked().is_some_and(|b| self.projects.with_untracked(|p| p.iter().any(|p| p.id == b && p.workspace_id == id))) {
            self.board.set(None);
        }
        self.projects.update(|p| p.retain(|p| p.workspace_id != id));
        self.convs.update(|cs| cs.retain(|c| c.workspace_id != Some(id)));
        self.messages.update(|m| m.retain(|k, _| !gone.contains(k)));
        self.unread.update(|u| u.retain(|k, _| !gone.contains(k)));
        if self.selected.get_untracked().is_some_and(|s| gone.contains(&s)) {
            self.selected.set(None);
        }
    }

    /// Conversation ids in sidebar order: DMs (most recent first), then each workspace's channels by name.
    pub fn sidebar_order(&self) -> Vec<i64> {
        let mut out: Vec<i64> = self.convs.with(|cs| cs.iter().filter(|c| c.is_dm()).map(|c| c.id).collect());
        for w in self.workspaces.get() {
            out.extend(self.channels(w.id).into_iter().map(|c| c.id));
        }
        out
    }

    /// A workspace's channels, sorted by name.
    pub fn channels(&self, ws: i64) -> Vec<Conversation> {
        let mut chans: Vec<Conversation> =
            self.convs.with(|cs| cs.iter().filter(|c| c.workspace_id == Some(ws) && c.is_channel()).cloned().collect());
        chans.sort_by(|a, b| a.name.cmp(&b.name));
        chans
    }

    // ---- live events ----

    fn connect(&self, attempt: u32) {
        let Some(token) = self.token() else { return };
        let server = api::server();
        let origin = if server.is_empty() {
            let loc = window().location();
            let proto = if loc.protocol().as_deref() == Ok("https:") { "wss" } else { "ws" };
            format!("{proto}://{}", loc.host().unwrap_or_default())
        } else {
            server.replacen("https://", "wss://", 1).replacen("http://", "ws://", 1)
        };
        let url = format!("{origin}/api/v1/events?token={}", js_sys::encode_uri_component(&token));
        let Ok(ws) = WebSocket::new(&url) else { return };
        let s = *self;

        let onopen = Closure::<dyn FnMut()>::new(move || {
            s.online.set(true);
            if attempt > 0 {
                s.catch_up();
            }
        });
        let onmessage = Closure::<dyn FnMut(MessageEvent)>::new(move |e: MessageEvent| {
            if let Some(text) = e.data().as_string() {
                s.on_event(&text);
            }
        });
        let my_token = token.clone();
        let ws_for_close = ws.clone();
        let onclose = Closure::<dyn FnMut()>::new(move || {
            s.online.set(false);
            // Only reconnect if this socket is still the current one for this session.
            let current = s.socket.with_value(|w| w.as_ref() == Some(&ws_for_close));
            if !current || s.token().as_deref() != Some(my_token.as_str()) {
                return;
            }
            let delay = (250u64 << attempt.min(5)).min(5000);
            set_timeout(move || s.connect(attempt + 1), Duration::from_millis(delay));
        });
        ws.set_onopen(Some(onopen.as_ref().unchecked_ref()));
        ws.set_onmessage(Some(onmessage.as_ref().unchecked_ref()));
        ws.set_onclose(Some(onclose.as_ref().unchecked_ref()));
        onopen.forget();
        onmessage.forget();
        onclose.forget();
        self.socket.set_value(Some(ws));
    }

    fn on_event(&self, text: &str) {
        // {"type", "data"}: read the type first and parse data straight into its type.
        // (A serde tagged enum would buffer the data and compile every type's parser twice.)
        #[derive(Deserialize)]
        struct Envelope<'a> {
            #[serde(rename = "type")]
            kind: &'a str,
            #[serde(borrow)]
            data: &'a serde_json::value::RawValue,
        }
        /// The small events, which carry only ids.
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Ids {
            id: i64,
            conversation_id: i64,
            workspace_id: i64,
            last_read_id: i64,
            user_id: i64,
            online: bool,
        }
        let Ok(env) = serde_json::from_str::<Envelope>(text) else { return };
        let data = env.data.get();
        fn parse<T: serde::de::DeserializeOwned>(d: &str) -> Option<T> {
            serde_json::from_str(d).ok()
        }
        let ids = || parse::<Ids>(data).unwrap_or_default();
        match env.kind {
            "message.created" => parse(data).iter().for_each(|m| self.merge(m)),
            "message.updated" => parse(data).iter().for_each(|m| self.apply_update(m)),
            "conversation.created" | "conversation.updated" => parse(data).into_iter().for_each(|c| self.upsert_conv(c)),
            "workspace.joined" => {
                parse(data).into_iter().for_each(|w| self.upsert_workspace(w));
                self.refresh_projects()
            }
            "task.message" => parse(data).iter().for_each(|m| { self.add_message(m); }),
            "task.updated" => parse(data).into_iter().for_each(|t| self.upsert_task(t)),
            "project.updated" => parse(data).into_iter().for_each(|p| self.upsert_project(p)),
            "agent.steps" => {
                if let Some(s) = parse::<api::Steps>(data) {
                    // Only for tasks someone has looked at; the rest load when they're opened.
                    if self.steps.with_untracked(|all| all.contains_key(&s.task_id)) {
                        self.steps.update(|all| all.entry(s.task_id).or_default().extend(s.steps.into_iter().map(|x| (x.seq, x))));
                    }
                }
            }
            "user.updated" => parse(data).into_iter().for_each(|u| self.update_user(u)),
            "workspace.left" => self.drop_workspace(ids().workspace_id),
            "message.deleted" => {
                let e = ids();
                self.remove_message(e.conversation_id, e.id)
            }
            "typing" => {
                let e = ids();
                self.set_typing(e.conversation_id, e.user_id)
            }
            "presence" => {
                let e = ids();
                self.present.update(|p| {
                    if e.online {
                        p.insert(e.user_id);
                    } else {
                        p.remove(&e.user_id);
                    }
                })
            }
            "conversation.read" => {
                let Ids { conversation_id, last_read_id, .. } = ids();
                // Read on another device: clear the badge if that covers the newest message.
                let newest = self.convs.with_untracked(|cs| {
                    cs.iter().find(|c| c.id == conversation_id).and_then(|c| c.last_message.as_ref().map(|m| m.id))
                });
                if newest.is_none_or(|n| n <= last_read_id) {
                    self.unread.update(|u| {
                        u.remove(&conversation_id);
                    });
                }
                self.read_sent.update_value(|r| {
                    let e = r.entry(conversation_id).or_default();
                    *e = (*e).max(last_read_id);
                });
            }
            _ => {}
        }
    }

    /// After a reconnect, re-sync the conversations we have open: new messages, and
    /// edits and deletes in the most recent page.
    fn catch_up(&self) {
        self.steps.set(HashMap::new()); // the open ones load again
        self.refresh_convs();
        self.refresh_projects();
        let open = self.board.get_untracked();
        self.tasks.update(|t| t.retain(|p, _| Some(*p) == open));
        if let Some(p) = open {
            self.load_tasks(p);
        }
        self.refresh_presence();
        let Some(token) = self.token() else { return };
        let loaded: Vec<i64> = self.messages.with_untracked(|m| m.keys().copied().collect());
        let s = *self;
        spawn_local(async move {
            for conv in loaded {
                if s.has_newer.with_untracked(|h| h.get(&conv).copied().unwrap_or(false)) {
                    continue;
                }
                let Ok(page) = api::messages(&token, conv, None, None).await else { continue };
                s.reconcile(conv, &page);
            }
        });
    }

    /// Makes the local list agree with the server's latest page.
    fn reconcile(&self, conv: i64, page: &[Message]) {
        let Some(min) = page.first().map(|m| m.id) else { return };
        let full = page.len() == 50;
        let me = self.me();
        self.messages.update(|all| {
            let Some(list) = all.get_mut(&conv) else { return };
            let local_max = list.iter().filter_map(|u| u.id).max().unwrap_or(0);
            if full && local_max < min {
                // Missed more than a page: start over from the latest page.
                list.retain(|u| u.id.is_none());
                let pending: Vec<UiMessage> = std::mem::take(list);
                *list = page.iter().map(UiMessage::from_server).collect();
                list.extend(pending);
                return;
            }
            // Drop messages deleted while we were away.
            list.retain(|u| u.id.is_none_or(|id| id < min || page.iter().any(|m| m.id == id)));
            for m in page {
                match list.iter_mut().find(|u| u.id == Some(m.id) || (m.author_id == me && m.client_id.as_deref() == Some(u.key.as_str()))) {
                    Some(u) => {
                        if u.body != m.body || u.work != m.work || u.reactions != m.reactions || u.edited != m.edited_at.is_some() || u.id.is_none() {
                            u.update_from(m);
                        }
                        u.id = Some(m.id);
                        u.status = Status::Sent;
                    }
                    None => {
                        let pos = list.iter().position(|u| u.id.is_none() || u.id > Some(m.id)).unwrap_or(list.len());
                        list.insert(pos, UiMessage::from_server(m));
                    }
                }
            }
        });
        if full {
            self.has_older.update(|h| {
                h.insert(conv, true);
            });
        }
    }

    /// Adds a message to its conversation, if that's loaded. Returns whether it wasn't there yet.
    fn add_message(&self, m: &Message) -> bool {
        let me = self.me();
        let mut is_new = false;
        self.clear_typing(m.conversation_id, m.author_id);
        let behind = self.has_newer.with_untracked(|h| h.get(&m.conversation_id).copied().unwrap_or(false));
        self.messages.update(|all| {
            let Some(list) = all.get_mut(&m.conversation_id) else { return };
            if behind && m.author_id != me {
                // Showing an older window: this arrives when the user scrolls down.
                is_new = true;
                return;
            }
            let existing = list.iter_mut().find(|u| {
                u.id == Some(m.id) || (m.author_id == me && m.client_id.as_deref() == Some(u.key.as_str()))
            });
            match existing {
                Some(u) => {
                    u.id = Some(m.id);
                    u.status = Status::Sent;
                    u.created_at = m.created_at.clone();
                }
                None => {
                    is_new = true;
                    // Keep confirmed messages in id order, ahead of pending ones.
                    let pos = list
                        .iter()
                        .position(|u| u.id.is_none() || u.id > Some(m.id))
                        .unwrap_or(list.len());
                    list.insert(pos, UiMessage::from_server(m));
                }
            }
        });
        is_new
    }

    /// Reconciles a server message into local state (from POST response or socket).
    fn merge(&self, m: &Message) {
        let me = self.me();
        let is_new = self.add_message(m);
        let known = self.convs.with_untracked(|cs| cs.iter().any(|c| c.id == m.conversation_id));
        if !known {
            self.refresh_convs();
            return;
        }
        self.convs.update(|cs| {
            if let Some(i) = cs.iter().position(|c| c.id == m.conversation_id) {
                let mut c = cs.remove(i);
                if c.last_message.as_ref().is_none_or(|l| l.id <= m.id) {
                    c.last_message = Some(m.clone());
                }
                cs.insert(0, c);
            }
        });
        let loaded = self.messages.with_untracked(|all| all.contains_key(&m.conversation_id));
        if m.author_id == me || !(is_new || !loaded) {
            return;
        }
        if self.selected.get_untracked() != Some(m.conversation_id) || !focused() {
            if self.selected.get_untracked() != Some(m.conversation_id) {
                self.unread.update(|u| *u.entry(m.conversation_id).or_default() += 1);
            }
        } else {
            self.mark_read(m.conversation_id);
        }
        self.notify(m);
    }

    fn notify(&self, m: &Message) {
        if focused() && self.selected.get_untracked() == Some(m.conversation_id) {
            return;
        }
        if !can_notify() || web_sys::Notification::permission() != web_sys::NotificationPermission::Granted {
            return;
        }
        let author = self.convs.with_untracked(|cs| {
            let name = cs.iter().flat_map(|c| c.members.iter()).find(|u| u.id == m.author_id).map(|u| u.display_name.clone());
            let task = cs.iter().find(|c| c.id == m.conversation_id && c.is_task()).and_then(|c| c.name.clone());
            name.map(|n| task.map_or(n.clone(), |t| format!("{n} on {t}")))
        });
        let opts = web_sys::NotificationOptions::new();
        opts.set_body(&m.summary());
        opts.set_tag(&format!("conv-{}", m.conversation_id));
        let Ok(n) = web_sys::Notification::new_with_options(&author.unwrap_or_else(|| "New message".into()), &opts) else { return };
        // Clicking it opens the conversation. (In the desktop app, desktop.js calls this.)
        let (s, conv, shown) = (*self, m.conversation_id, n.clone());
        n.set_onclick(Some(Closure::once_into_js(move || {
            let _ = window().focus();
            shown.close();
            if s.session.with_untracked(Option::is_some) {
                s.dialog.set(None);
                s.lightbox.set(None);
                s.select(conv);
            }
        }).unchecked_ref()));
    }

    // ---- actions ----

    pub fn select(&self, conv: i64) {
        // A task opens over its board; anything else replaces it.
        if !self.convs.with_untracked(|cs| cs.iter().any(|c| c.id == conv && c.is_task())) {
            self.board.set(None);
        }
        self.selected.set(Some(conv));
        self.editing.set(None);
        self.unread.update(|u| {
            u.remove(&conv);
        });
        // Coming back to a conversation left scrolled into the past: show the latest instead.
        if self.has_newer.with_untracked(|h| h.get(&conv).copied().unwrap_or(false)) {
            self.has_newer.update(|h| {
                h.remove(&conv);
            });
            self.messages.update(|m| {
                m.remove(&conv);
            });
        }
        if self.messages.with_untracked(|m| m.contains_key(&conv)) {
            // Cached: shown already; quietly bring it up to date.
            if self.stale.try_update_value(|s| s.remove(&conv)).unwrap_or(false) {
                if let Some(token) = self.token() {
                    let s = *self;
                    spawn_local(async move {
                        if let Ok(page) = api::messages(&token, conv, None, None).await {
                            s.reconcile(conv, &page);
                            s.mark_read(conv);
                        }
                    });
                }
                return;
            }
            self.mark_read(conv);
            return;
        }
        let Some(token) = self.token() else { return };
        let s = *self;
        spawn_local(async move {
            match api::messages(&token, conv, None, None).await {
                Ok(batch) => {
                    s.has_older.update(|h| {
                        h.insert(conv, batch.len() == 50);
                    });
                    s.messages.update(|all| {
                        let list = all.entry(conv).or_default();
                        // Socket events may have arrived while loading; keep them.
                        let extra: Vec<UiMessage> =
                            list.drain(..).filter(|u| !batch.iter().any(|m| Some(m.id) == u.id)).collect();
                        *list = batch.iter().map(UiMessage::from_server).collect();
                        list.extend(extra);
                    });
                    s.mark_read(conv);
                }
                Err(e) => {
                    s.handle_err(&e);
                }
            }
        });
    }

    /// Loads the page of messages before the oldest one shown. Returns false if nothing to load.
    pub fn load_older(&self, conv: i64, done: impl FnOnce() + 'static) -> bool {
        if !self.has_older.with_untracked(|h| h.get(&conv).copied().unwrap_or(false)) {
            return false;
        }
        let Some(oldest) = self.messages.with_untracked(|m| m.get(&conv).and_then(|l| l.first()).and_then(|u| u.id))
        else {
            return false;
        };
        let Some(token) = self.token() else { return false };
        // Mark as loading so scroll events don't fire duplicate requests.
        self.has_older.update(|h| {
            h.insert(conv, false);
        });
        let s = *self;
        spawn_local(async move {
            if let Ok(batch) = api::messages(&token, conv, Some(oldest), None).await {
                s.has_older.update(|h| {
                    h.insert(conv, batch.len() == 50);
                });
                s.messages.update(|all| {
                    let list = all.entry(conv).or_default();
                    let older: Vec<UiMessage> = batch.iter().map(UiMessage::from_server).collect();
                    list.splice(0..0, older);
                });
                done();
            } else {
                s.has_older.update(|h| {
                    h.insert(conv, true);
                });
            }
        });
        true
    }

    /// Loads a conversation's slash commands (once per page load).
    pub fn load_commands(&self, conv: i64) {
        if self.commands.with_untracked(|c| c.0 == conv) {
            return;
        }
        self.commands.set((conv, vec![]));
        let (s, Some(token)) = (*self, self.token()) else { return };
        spawn_local(async move {
            if let Ok(list) = api::commands(&token, conv).await {
                s.commands.try_update(|c| if c.0 == conv { c.1 = list });
            }
        });
    }

    /// If `body` is "/name args" for a command here, runs it and returns true.
    pub fn try_command(&self, conv: i64, body: &str) -> bool {
        let Some(rest) = body.strip_prefix('/') else { return false };
        let (name, text) = rest.split_once(char::is_whitespace).unwrap_or((rest, ""));
        let name = name.to_lowercase();
        if !self.commands.with_untracked(|c| c.0 == conv && c.1.iter().any(|c| c.command == name)) {
            return false;
        }
        let (s, Some(token), text) = (*self, self.token(), text.trim().to_string()) else { return true };
        self.command_error.set(None);
        spawn_local(async move {
            if let Err(e) = api::run_command(&token, conv, &name, &text).await {
                s.command_error.try_set(Some((conv, format!("/{name}: {e}"))));
            }
        });
        true
    }

    /// Shows the message immediately, then confirms it with the server.
    /// Finished uploads in the composer are sent with it.
    pub fn send(&self, conv: i64, body: String) {
        let key = new_client_id();
        let attachments: Vec<Attachment> = self.take_uploads(conv);
        let ids: Vec<i64> = attachments.iter().map(|a| a.id).collect();
        let mut reply_to = None;
        self.replying.update(|r| reply_to = r.remove(&conv));
        self.typing_sent.update_value(|t| {
            t.remove(&conv);
        });
        self.messages.update(|all| {
            all.entry(conv).or_default().push(UiMessage {
                key: key.clone(),
                id: None,
                author_id: self.me(),
                body: body.clone(),
                created_at: now_iso(),
                status: Status::Pending,
                attachments,
                edited: false,
                reply_to: reply_to.clone(),
                reactions: vec![],
                preview: None,
                work: None,
                rev: 0,
            })
        });
        self.deliver(conv, key, body, ids, reply_to.map(|r| r.id));
    }

    pub fn retry(&self, conv: i64, key: String) {
        let msg = self.messages.with_untracked(|all| {
            all.get(&conv).and_then(|l| l.iter().find(|u| u.key == key)).cloned()
        });
        let Some(msg) = msg else { return };
        self.set_status(conv, &key, Status::Pending);
        self.deliver(conv, key, msg.body, msg.attachments.iter().map(|a| a.id).collect(), msg.reply_to.map(|r| r.id));
    }

    fn deliver(&self, conv: i64, key: String, body: String, attachment_ids: Vec<i64>, reply_to: Option<i64>) {
        let Some(token) = self.token() else { return };
        let s = *self;
        spawn_local(async move {
            // The client_id makes retries safe: the server returns the original message.
            match api::send_message(&token, conv, &body, &key, &attachment_ids, reply_to).await {
                Ok(m) => s.merge(&m),
                Err(e) => {
                    if !s.handle_err(&e) {
                        s.set_status(conv, &key, Status::Failed);
                    }
                }
            }
        });
    }

    fn set_status(&self, conv: i64, key: &str, status: Status) {
        self.messages.update(|all| {
            if let Some(u) = all.get_mut(&conv).and_then(|l| l.iter_mut().find(|u| u.key == key)) {
                u.status = status;
            }
        });
    }

    /// Opens (or creates) a DM with a user and selects it.
    pub fn open_dm(&self, username: String) {
        let Some(token) = self.token() else { return };
        let s = *self;
        spawn_local(async move {
            match api::open_dm(&token, &username).await {
                Ok(c) => {
                    let id = c.id;
                    s.upsert_conv(c);
                    s.select(id);
                }
                Err(e) => {
                    s.handle_err(&e);
                }
            }
        });
    }

    // ---- what AI agents do ----

    /// Loads an agent's steps, once. Later ones arrive as events.
    pub fn load_steps(&self, task: i64) {
        if self.steps.with(|all| all.contains_key(&task)) {
            return;
        }
        let (s, Some(token)) = (*self, self.token()) else { return };
        self.steps.update(|all| {
            all.insert(task, BTreeMap::new());
        });
        spawn_local(async move {
            match api::agent_steps(&token, task).await {
                Ok(got) => s.steps.update(|all| {
                    let list = all.entry(task).or_default();
                    for x in got.steps {
                        list.entry(x.seq).or_insert(x); // one that's there came as an event, so it's newer
                    }
                }),
                Err(e) => drop(s.handle_err(&e)),
            }
        });
    }

    pub fn stop_agent(&self, task: i64) {
        let (s, Some(token)) = (*self, self.token()) else { return };
        spawn_local(async move {
            if let Err(e) = api::stop_agent(&token, task).await {
                s.handle_err(&e);
            }
        });
    }

    // ---- projects and tasks ----

    pub fn refresh_projects(&self) {
        let (s, Some(token)) = (*self, self.token()) else { return };
        spawn_local(async move {
            if let Ok(p) = api::projects(&token).await {
                s.projects.set(p);
            }
        });
    }

    pub fn upsert_project(&self, p: Project) {
        self.projects.update(|ps| {
            ps.retain(|x| x.id != p.id);
            ps.push(p);
            ps.sort_by_key(|p| p.name.to_lowercase());
        });
    }

    /// Finds a project by the key in a ref like WEM-12, in the workspace `ws` if it has one.
    pub fn project_of(&self, key: &str, ws: Option<i64>) -> Option<i64> {
        let key = key.split('-').next().unwrap_or_default();
        self.projects.with(|ps| {
            let find = |same: bool| ps.iter().find(|p| p.key == key && (!same || Some(p.workspace_id) == ws)).map(|p| p.id);
            find(true).or_else(|| find(false))
        })
    }

    /// Opens a project's board.
    pub fn open_board(&self, project: i64) {
        self.selected.set(None);
        self.board.set(Some(project));
        self.load_tasks(project);
    }

    /// Loads a project's tasks, once, and the people they can be given to.
    pub fn load_tasks(&self, project: i64) {
        if let Some(ws) = self.projects.with_untracked(|p| p.iter().find(|p| p.id == project).map(|p| p.workspace_id)) {
            self.load_people(ws);
        }
        if self.tasks.with_untracked(|t| t.contains_key(&project)) {
            return;
        }
        let (s, Some(token)) = (*self, self.token()) else { return };
        spawn_local(async move {
            match api::tasks(&token, project).await {
                Ok(list) => s.tasks.update(|t| {
                    t.insert(project, list);
                }),
                Err(e) => drop(s.handle_err(&e)),
            }
        });
    }

    pub fn load_people(&self, ws: i64) {
        let (s, Some(token)) = (*self, self.token()) else { return };
        spawn_local(async move {
            if let Ok(list) = api::members(&token, ws).await {
                let people = list.into_iter().filter(|m| m.role == "owner" || m.role == "member")
                    .map(|m| User { id: m.id, username: m.username, display_name: m.display_name, avatar: m.avatar, bot: false });
                s.people.set((ws, people.collect()));
            }
        });
    }

    /// Adds or replaces a task on its board, if that's loaded. Open tasks go by priority, closed ones last.
    pub fn upsert_task(&self, t: Task) {
        self.tasks.update(|all| {
            let Some(list) = all.get_mut(&t.project_id) else { return };
            // An older change may arrive after a newer one.
            if list.iter().any(|x| x.id == t.id && x.updated_at > t.updated_at) {
                return;
            }
            list.retain(|x| x.id != t.id);
            list.push(t);
            list.sort_by(|a, b| {
                let rank = |t: &Task| (t.closed_at.is_some(), ["high", "normal", "low"].iter().position(|p| *p == t.priority));
                match (&a.closed_at, &b.closed_at) {
                    (Some(x), Some(y)) => y.cmp(x),
                    _ => rank(a).cmp(&rank(b)).then(a.id.cmp(&b.id)),
                }
            });
        });
    }

    /// Opens a task with its discussion.
    pub fn open_task(&self, project: i64, number: i64) {
        let (s, Some(token)) = (*self, self.token()) else { return };
        spawn_local(async move {
            match api::task(&token, project, number).await {
                Ok(d) => {
                    let conv = d.conversation.id;
                    if !s.convs.with_untracked(|cs| cs.iter().any(|c| c.id == conv)) {
                        s.convs.update(|cs| cs.push(d.conversation));
                    }
                    s.upsert_task(d.task);
                    s.dialog.set(None);
                    s.board.set(Some(project));
                    s.select(conv);
                }
                Err(e) => drop(s.handle_err(&e)),
            }
        });
    }

    /// Changes a task: shows it at once, then what the server says.
    pub fn save_task(&self, t: Task, body: serde_json::Value) {
        let (s, Some(token)) = (*self, self.token()) else { return };
        let old = self.tasks.with_untracked(|all| all.get(&t.project_id).and_then(|l| l.iter().find(|x| x.id == t.id)).cloned());
        let (project, number) = (t.project_id, t.number);
        self.upsert_task(t);
        spawn_local(async move {
            match api::save_task(&token, project, Some(number), &body).await {
                Ok(t) => s.upsert_task(t),
                Err(e) => {
                    if !s.handle_err(&e) {
                        old.into_iter().for_each(|t| s.upsert_task(t));
                    }
                }
            }
        });
    }

    // ---- editing, reactions, read state, typing, jumping ----

    fn apply_update(&self, m: &Message) {
        let quote: String = m.body.chars().take(200).collect();
        self.messages.update(|all| {
            let Some(list) = all.get_mut(&m.conversation_id) else { return };
            for u in list.iter_mut() {
                if u.id == Some(m.id) {
                    u.update_from(m);
                } else if let Some(r) = u.reply_to.as_mut().filter(|r| r.id == m.id && r.body != quote) {
                    // Replies quote this message: keep the quote current.
                    r.body = quote.clone();
                    u.rev += 1;
                }
            }
        });
        self.convs.update(|cs| {
            if let Some(c) = cs.iter_mut().find(|c| c.id == m.conversation_id) {
                if c.last_message.as_ref().is_some_and(|l| l.id == m.id) {
                    c.last_message = Some(m.clone());
                }
            }
        });
    }

    fn remove_message(&self, conv: i64, id: i64) {
        self.messages.update(|all| {
            if let Some(l) = all.get_mut(&conv) {
                l.retain(|u| u.id != Some(id));
                for u in l.iter_mut() {
                    if let Some(r) = u.reply_to.as_mut().filter(|r| r.id == id && !r.deleted) {
                        r.deleted = true;
                        r.body.clear();
                        u.rev += 1;
                    }
                }
            }
        });
        if self.editing.get_untracked() == Some(id) {
            self.editing.set(None);
        }
        let was_last = self.convs.with_untracked(|cs| {
            cs.iter().any(|c| c.id == conv && c.last_message.as_ref().is_some_and(|l| l.id == id))
        });
        if was_last {
            self.refresh_convs();
        }
    }

    pub fn edit(&self, conv: i64, id: i64, body: String) {
        let Some(token) = self.token() else { return };
        self.editing.set(None);
        let mut old = None;
        self.messages.update(|all| {
            if let Some(u) = all.get_mut(&conv).and_then(|l| l.iter_mut().find(|u| u.id == Some(id))) {
                old = Some(std::mem::replace(&mut u.body, body.clone()));
                u.edited = true;
                u.rev += 1;
            }
        });
        let s = *self;
        spawn_local(async move {
            match api::edit_message(&token, id, &body).await {
                Ok(m) => s.apply_update(&m),
                Err(e) => {
                    if !s.handle_err(&e) {
                        // Put the old text back.
                        s.messages.update(|all| {
                            if let (Some(u), Some(old)) =
                                (all.get_mut(&conv).and_then(|l| l.iter_mut().find(|u| u.id == Some(id))), old)
                            {
                                u.body = old;
                                u.rev += 1;
                            }
                        });
                    }
                }
            }
        });
    }

    /// Takes the preview off your message; the change comes back as an event.
    pub fn delete_preview(&self, id: i64) {
        let (s, Some(token)) = (*self, self.token()) else { return };
        spawn_local(async move {
            if let Err(e) = api::delete_preview(&token, id).await {
                s.handle_err(&e);
            }
        });
    }

    pub fn delete(&self, conv: i64, id: i64) {
        let Some(token) = self.token() else { return };
        self.remove_message(conv, id);
        let s = *self;
        spawn_local(async move {
            if let Err(e) = api::delete_message(&token, id).await {
                if !s.handle_err(&e) {
                    // Reload so the message comes back.
                    if let Ok(page) = api::messages(&token, conv, None, None).await {
                        s.reconcile(conv, &page);
                    }
                }
            }
        });
    }

    pub fn toggle_reaction(&self, conv: i64, id: i64, emoji: String) {
        let Some(token) = self.token() else { return };
        let me = self.me();
        let mut on = true;
        self.messages.update(|all| {
            let Some(u) = all.get_mut(&conv).and_then(|l| l.iter_mut().find(|u| u.id == Some(id))) else { return };
            match u.reactions.iter_mut().position(|r| r.emoji == emoji) {
                Some(i) if u.reactions[i].user_ids.contains(&me) => {
                    on = false;
                    u.reactions[i].user_ids.retain(|x| *x != me);
                    if u.reactions[i].user_ids.is_empty() {
                        u.reactions.remove(i);
                    }
                }
                Some(i) => u.reactions[i].user_ids.push(me),
                None => u.reactions.push(Reaction { emoji: emoji.clone(), user_ids: vec![me] }),
            }
            u.rev += 1;
        });
        let s = *self;
        spawn_local(async move {
            match api::react(&token, id, &emoji, on).await {
                Ok(m) => s.apply_update(&m),
                Err(e) => {
                    s.handle_err(&e);
                }
            }
        });
    }

    /// Tells the server (and our other devices) we've read the conversation's newest message.
    pub fn mark_read(&self, conv: i64) {
        let Some(token) = self.token() else { return };
        let newest = self.messages.with_untracked(|all| {
            all.get(&conv).and_then(|l| l.iter().filter_map(|u| u.id).max())
        });
        let Some(newest) = newest else { return };
        if self.read_sent.with_value(|r| r.get(&conv).is_some_and(|x| *x >= newest)) {
            return;
        }
        self.read_sent.update_value(|r| {
            r.insert(conv, newest);
        });
        spawn_local(async move { api::mark_read(&token, conv, newest).await });
    }

    /// Lets the others know we're typing, at most every 3 seconds.
    pub fn send_typing(&self, conv: i64) {
        let now = js_sys::Date::now();
        if self.typing_sent.with_value(|t| t.get(&conv).is_some_and(|x| now - x < 3000.0)) {
            return;
        }
        self.typing_sent.update_value(|t| {
            t.insert(conv, now);
        });
        let Some(token) = self.token() else { return };
        spawn_local(async move { api::typing(&token, conv).await });
    }

    fn set_typing(&self, conv: i64, user: i64) {
        let until = js_sys::Date::now() + TYPING_MS;
        self.typing.update(|t| {
            let l = t.entry(conv).or_default();
            l.retain(|(u, _)| *u != user);
            l.push((user, until));
        });
        let s = *self;
        set_timeout(
            move || {
                let now = js_sys::Date::now();
                s.typing.try_update(|t| {
                    for l in t.values_mut() {
                        l.retain(|(_, until)| *until > now);
                    }
                    t.retain(|_, l| !l.is_empty());
                });
            },
            Duration::from_millis(TYPING_MS as u64 + 50),
        );
    }

    fn clear_typing(&self, conv: i64, user: i64) {
        if self.typing.with_untracked(|t| t.get(&conv).is_some_and(|l| l.iter().any(|(u, _)| *u == user))) {
            self.typing.update(|t| {
                if let Some(l) = t.get_mut(&conv) {
                    l.retain(|(u, _)| *u != user);
                }
            });
        }
    }

    /// Opens a conversation at a specific message (from search) and highlights it.
    pub fn jump_to(&self, conv: i64, id: i64) {
        let loaded = self.messages.with_untracked(|all| all.get(&conv).is_some_and(|l| l.iter().any(|u| u.id == Some(id))));
        if loaded && !self.has_newer.with_untracked(|h| h.contains_key(&conv)) {
            self.select(conv);
            self.highlight.set(Some(id));
            return;
        }
        let Some(token) = self.token() else { return };
        let s = *self;
        spawn_local(async move {
            let Ok(batch) = api::messages_around(&token, conv, id).await else { return };
            let newest = s.convs.with_untracked(|cs| {
                cs.iter().find(|c| c.id == conv).and_then(|c| c.last_message.as_ref().map(|m| m.id))
            });
            let at_end = batch.last().map(|m| m.id) >= newest;
            s.messages.update(|all| {
                all.insert(conv, batch.iter().map(UiMessage::from_server).collect());
            });
            s.has_older.update(|h| {
                h.insert(conv, true);
            });
            s.has_newer.update(|h| {
                h.insert(conv, !at_end);
            });
            s.selected.set(Some(conv));
            s.unread.update(|u| {
                u.remove(&conv);
            });
            s.highlight.set(Some(id));
        });
    }

    /// Loads messages after the newest one shown, when looking at an older window.
    pub fn load_newer(&self, conv: i64) {
        if !self.has_newer.with_untracked(|h| h.get(&conv).copied().unwrap_or(false)) {
            return;
        }
        let Some(after) = self.messages.with_untracked(|m| m.get(&conv).and_then(|l| l.iter().filter_map(|u| u.id).max()))
        else {
            return;
        };
        let Some(token) = self.token() else { return };
        // Mark as loading so scroll events don't fire duplicate requests.
        self.has_newer.update(|h| {
            h.insert(conv, false);
        });
        let s = *self;
        spawn_local(async move {
            match api::messages(&token, conv, None, Some(after)).await {
                Ok(batch) => {
                    let more = batch.len() == 50;
                    s.messages.update(|all| {
                        let list = all.entry(conv).or_default();
                        list.extend(batch.iter().filter(|m| !list.iter().any(|u| u.id == Some(m.id))).map(UiMessage::from_server).collect::<Vec<_>>());
                    });
                    s.has_newer.update(|h| {
                        if more {
                            h.insert(conv, true);
                        } else {
                            h.remove(&conv);
                        }
                    });
                    if !more {
                        s.mark_read(conv);
                    }
                }
                Err(_) => s.has_newer.update(|h| {
                    h.insert(conv, true);
                }),
            }
        });
    }

    // ---- uploads and profile ----

    /// Starts uploading files picked, dropped or pasted into a conversation's composer.
    pub fn add_files(&self, conv: i64, files: Vec<web_sys::File>) {
        let Some(token) = self.token() else { return };
        for file in files {
            let id = self.next_upload.get_value();
            self.next_upload.set_value(id + 1);
            let count = self.uploads.with_untracked(|u| u.get(&conv).map_or(0, |l| l.len()));
            let error = if count >= MAX_FILES {
                Some(format!("Up to {MAX_FILES} files per message."))
            } else if file.size() > MAX_FILE_BYTES {
                Some("Too big (max 25 MB)".to_string())
            } else {
                None
            };
            let preview = (error.is_none() && file.type_().starts_with("image/"))
                .then(|| web_sys::Url::create_object_url_with_blob(&file).ok())
                .flatten();
            let failed = error.is_some();
            self.uploads.update(|u| {
                u.entry(conv).or_default().push(Upload { id, name: file.name(), preview, progress: 0.0, done: None, error })
            });
            if failed {
                continue;
            }
            let s = *self;
            let xhr = api::upload(
                &token,
                conv,
                &file,
                move |p| s.update_upload(conv, id, |u| u.progress = p),
                move |res| {
                    s.xhrs.update_value(|x| {
                        x.remove(&id);
                    });
                    match res {
                        Ok(a) => s.update_upload(conv, id, |u| {
                            u.progress = 1.0;
                            u.done = Some(a);
                        }),
                        Err(e) => {
                            if !s.handle_err(&e) {
                                s.update_upload(conv, id, |u| u.error = Some(e.to_string()));
                            }
                        }
                    }
                },
            );
            match xhr {
                Some(x) => self.xhrs.update_value(|m| {
                    m.insert(id, x);
                }),
                None => self.update_upload(conv, id, |u| u.error = Some("Couldn't start the upload.".into())),
            }
        }
    }

    fn update_upload(&self, conv: i64, id: u32, f: impl FnOnce(&mut Upload)) {
        self.uploads.update(|all| {
            if let Some(u) = all.get_mut(&conv).and_then(|l| l.iter_mut().find(|u| u.id == id)) {
                f(u);
            }
        });
    }

    /// Cancels (or dismisses) a file in the composer.
    pub fn remove_upload(&self, conv: i64, id: u32) {
        if let Some(x) = self.xhrs.try_update_value(|x| x.remove(&id)).flatten() {
            let _ = x.abort();
        }
        self.uploads.update(|all| {
            if let Some(l) = all.get_mut(&conv) {
                if let Some(u) = l.iter().find(|u| u.id == id) {
                    revoke(&u.preview);
                }
                l.retain(|u| u.id != id);
            }
        });
    }

    /// True while any file in the composer is still uploading.
    pub fn uploading(&self, conv: i64) -> bool {
        self.uploads.with(|u| u.get(&conv).is_some_and(|l| l.iter().any(|u| u.done.is_none() && u.error.is_none())))
    }

    pub fn has_uploads(&self, conv: i64) -> bool {
        self.uploads.with(|u| u.get(&conv).is_some_and(|l| l.iter().any(|u| u.done.is_some())))
    }

    /// Clears the composer's files, returning the uploaded ones.
    fn take_uploads(&self, conv: i64) -> Vec<Attachment> {
        let mut list = Vec::new();
        self.uploads.update(|u| list = u.remove(&conv).unwrap_or_default());
        list.into_iter()
            .filter_map(|u| {
                revoke(&u.preview);
                u.done
            })
            .collect()
    }

    /// Applies a profile change (name or avatar) everywhere the user appears.
    pub fn update_user(&self, u: User) {
        self.convs.update(|cs| {
            for c in cs.iter_mut() {
                for m in c.members.iter_mut().filter(|m| m.id == u.id) {
                    *m = u.clone();
                }
            }
        });
        if u.id == self.me() {
            if let Some(mut session) = self.session.get_untracked() {
                session.user = u;
                if let Some(s) = storage() {
                    let _ = s.set_item(SESSION_KEY, &serde_json::to_string(&session).unwrap_or_default());
                }
                self.session.set(Some(session));
            }
        }
    }
}

fn revoke(url: &Option<String>) {
    if let Some(p) = url {
        let _ = web_sys::Url::revoke_object_url(p);
    }
}

/// Safari on iPhones has no Notification at all, and touching it there would crash the app.
fn can_notify() -> bool {
    js_sys::Reflect::has(&window(), &"Notification".into()).unwrap_or(false)
}

/// True when the user is looking at the app.
pub fn focused() -> bool {
    let doc = document();
    !doc.hidden() && doc.has_focus().unwrap_or(false)
}
