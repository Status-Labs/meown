//! Thin client for the Meown HTTP API (same origin, /api/v1).

use gloo_net::http::{Request, RequestBuilder};
use serde::{de::DeserializeOwned, Deserialize, Serialize};

const SERVER_KEY: &str = "meown.server";
pub const DEFAULT_DESKTOP_SERVER: &str = "http://127.0.0.1:8080";

/// True when running inside the Tauri desktop shell.
pub fn is_desktop() -> bool {
    js_sys::Reflect::has(&web_sys::window().unwrap(), &"__TAURI_INTERNALS__".into()).unwrap_or(false)
}

fn storage() -> Option<web_sys::Storage> {
    web_sys::window()?.local_storage().ok().flatten()
}

/// The server origin, e.g. "https://chat.example.com". Empty means same origin (the web app).
pub fn server() -> String {
    let saved = storage().and_then(|s| s.get_item(SERVER_KEY).ok().flatten()).unwrap_or_default();
    if !saved.is_empty() {
        return saved;
    }
    if is_desktop() { DEFAULT_DESKTOP_SERVER.to_string() } else { String::new() }
}

pub fn set_server(url: &str) {
    let url = url.trim().trim_end_matches('/');
    if let Some(s) = storage() {
        let _ = s.set_item(SERVER_KEY, url);
    }
}

fn base() -> String {
    format!("{}/api/v1", server())
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct User {
    pub id: i64,
    pub username: String,
    pub display_name: String,
    /// Avatar blob key; see `avatar_url`.
    #[serde(default)]
    pub avatar: Option<String>,
    #[serde(default)]
    pub bot: bool,
}

/// Turns a server-relative path (e.g. a signed file link) into a URL this client can load.
pub fn abs(path: &str) -> String {
    format!("{}{path}", server())
}

pub fn avatar_url(key: &str) -> String {
    format!("{}/avatars/{key}", base())
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Attachment {
    pub id: i64,
    pub name: String,
    pub content_type: String,
    pub size: i64,
    #[serde(default)]
    pub width: Option<u32>,
    #[serde(default)]
    pub height: Option<u32>,
    /// Signed, server-relative link to the file.
    pub url: String,
    /// Smaller preview for large images.
    #[serde(default)]
    pub thumb_url: Option<String>,
}

impl Attachment {
    /// True for images the browser can show inline.
    pub fn is_image(&self) -> bool {
        self.width.is_some() && self.height.is_some()
    }
}

/// "1.2 MB" style size. Integer math only: formatting floats would pull ~10 KB of code into the bundle.
pub fn human_size(n: i64) -> String {
    if n < 1024 {
        format!("{n} B")
    } else if n < 1024 * 1024 {
        format!("{} KB", (n + 512) / 1024)
    } else {
        let tenths = (n * 10 + 524_288) / 1_048_576;
        format!("{}.{} MB", tenths / 10, tenths % 10)
    }
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Message {
    pub id: i64,
    pub conversation_id: i64,
    pub author_id: i64,
    pub body: String,
    pub client_id: Option<String>,
    pub created_at: String,
    #[serde(default)]
    pub edited_at: Option<String>,
    #[serde(default)]
    pub attachments: Vec<Attachment>,
    #[serde(default)]
    pub reply_to: Option<ReplyRef>,
    #[serde(default)]
    pub reactions: Vec<Reaction>,
    #[serde(default)]
    pub preview: Option<Preview>,
    #[serde(default)]
    pub work: Option<Work>,
}

/// The AI agent's task whose progress a message shows.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Work {
    pub task_id: i64,
    /// queued, running, done, stopped or failed
    pub state: String,
    pub stopping: bool,
    /// Whether what it did was saved on OpenKnow: waiting, saved or failed, or empty.
    #[serde(default)]
    pub session: String,
    #[serde(default)]
    pub session_url: String,
    #[serde(default)]
    pub session_error: String,
}

impl Work {
    pub fn active(&self) -> bool {
        self.state == "queued" || self.state == "running"
    }
}

/// One thing an agent did.
#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Step {
    pub seq: i32,
    /// thought, text or tool
    pub kind: String,
    pub title: String,
    pub input: String,
    pub output: String,
    pub status: String,
}

#[derive(Deserialize)]
pub struct Steps {
    pub task_id: i64,
    pub steps: Vec<Step>,
}

/// What a message's first link leads to.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Preview {
    pub url: String,
    pub site: String,
    pub title: String,
    pub description: String,
    pub image_only: bool,
    pub width: Option<u32>,
    pub height: Option<u32>,
    pub image_url: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct ReplyRef {
    pub id: i64,
    pub author_id: i64,
    pub body: String,
    #[serde(default)]
    pub deleted: bool,
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Reaction {
    pub emoji: String,
    pub user_ids: Vec<i64>,
}

impl Message {
    /// One-line summary for previews and notifications.
    pub fn summary(&self) -> String {
        if !self.body.is_empty() {
            return self.body.clone();
        }
        match self.attachments.as_slice() {
            [] => String::new(),
            [a] if a.is_image() => "📷 Photo".into(),
            [a] => format!("📎 {}", a.name),
            many => format!("📎 {} files", many.len()),
        }
    }
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Conversation {
    pub id: i64,
    /// "dm", "channel" or "task"
    pub kind: String,
    #[serde(default)]
    pub workspace_id: Option<i64>,
    #[serde(default)]
    pub name: Option<String>,
    #[serde(default)]
    pub private: bool,
    #[serde(default)]
    pub has_guests: bool,
    pub members: Vec<User>,
    /// People who left and bots that were removed.
    #[serde(default)]
    pub former_members: Vec<User>,
    pub last_message: Option<Message>,
    /// Only in the conversation list: the server's unread count for you.
    #[serde(default)]
    pub unread_count: Option<u32>,
}

impl Conversation {
    pub fn is_channel(&self) -> bool {
        self.kind == "channel"
    }
    pub fn is_dm(&self) -> bool {
        self.kind == "dm"
    }
    /// The discussion of a task; its name is the task's ref, like WEM-12.
    pub fn is_task(&self) -> bool {
        self.kind == "task"
    }
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Workspace {
    pub id: i64,
    pub name: String,
    /// The current user's role: "owner", "member" or "guest".
    pub role: String,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Member {
    pub id: i64,
    pub username: String,
    pub display_name: String,
    #[serde(default)]
    pub avatar: Option<String>,
    pub role: String,
}

/// An AI agent: a bot that works on tasks people give it.
#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Agent {
    pub id: i64,
    pub username: String,
    pub display_name: String,
    #[serde(default)]
    pub avatar: Option<String>,
    pub agent: String,
    pub provider: String,
    pub model: String,
    pub instructions: String,
    pub time_limit_minutes: u32,
    pub key_hint: String,
    #[serde(default)]
    pub connections: Vec<Connection>,
    /// Its sessions are saved on the workspace's OpenKnow server.
    #[serde(default)]
    pub openknow: bool,
}

/// Another app an agent can use. Only owners get the address and the token's end.
#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Connection {
    pub name: String,
    #[serde(default)]
    pub url: String,
    #[serde(default)]
    pub token_hint: String,
}

/// Where a workspace saves its agents' sessions, and who can read them.
#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct OpenKnow {
    pub url: String,
    pub account: String,
    pub token_hint: String,
    pub readers: Vec<String>,
    pub team: bool,
}

#[derive(Clone, Debug, Deserialize)]
pub struct OpenKnowSettings {
    pub openknow: Option<OpenKnow>,
    /// Saved sessions that the current readers don't apply to yet.
    pub updating: u32,
}

#[derive(Clone, Debug, Deserialize)]
pub struct Agents {
    /// False when the server isn't set up to run agents.
    pub enabled: bool,
    pub agents: Vec<Agent>,
    /// Only for owners.
    #[serde(default)]
    pub removed: Vec<RemovedAgent>,
}

#[derive(Clone, Debug, Deserialize)]
pub struct RemovedAgent {
    pub username: String,
    pub display_name: String,
    pub agent: String,
    pub model: String,
    pub removed_at: String,
    pub removed_by: String,
    pub tasks: u32,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Invite {
    pub code: String,
    pub workspace_id: i64,
    pub workspace_name: String,
    pub role: String,
    pub invited_by: User,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Session {
    pub token: String,
    pub user: User,
}

#[derive(Clone, Debug)]
pub enum ApiError {
    /// The token is no longer valid; the user must sign in again.
    Unauthorized,
    /// The server rejected the request with a message to show.
    Server(String),
    /// Network failure or bad response; worth retrying.
    Network,
}

impl std::fmt::Display for ApiError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            ApiError::Unauthorized => write!(f, "Please sign in again."),
            ApiError::Server(m) => {
                let mut c = m.chars();
                let first = c.next().map(|c| c.to_uppercase().collect::<String>()).unwrap_or_default();
                write!(f, "{first}{}.", c.as_str().trim_end_matches('.'))
            }
            ApiError::Network => write!(f, "Can't reach the server."),
        }
    }
}

#[derive(Deserialize)]
struct ErrorBody {
    error: ErrorDetail,
}
#[derive(Deserialize)]
struct ErrorDetail {
    code: String,
    message: String,
}

async fn error_from(resp: gloo_net::http::Response) -> ApiError {
    let status = resp.status();
    match resp.json::<ErrorBody>().await {
        // Only a rejected token means the session is over; a 401 from login
        // ("invalid_credentials") is a normal error to show.
        Ok(e) if e.error.code == "unauthorized" => ApiError::Unauthorized,
        Ok(e) => ApiError::Server(e.error.message),
        Err(_) if status == 401 => ApiError::Unauthorized,
        Err(_) => ApiError::Network,
    }
}

/// Sends a request and returns the response body. Not generic, so the network code is compiled once.
async fn send_raw(req: Result<Request, gloo_net::Error>) -> Result<String, ApiError> {
    let resp = req.map_err(|_| ApiError::Network)?.send().await.map_err(|_| ApiError::Network)?;
    if !resp.ok() {
        return Err(error_from(resp).await);
    }
    resp.text().await.map_err(|_| ApiError::Network)
}

async fn send<T: DeserializeOwned>(req: Result<Request, gloo_net::Error>) -> Result<T, ApiError> {
    let text = send_raw(req).await?;
    serde_json::from_str(&text).map_err(|_| ApiError::Network)
}

/// For endpoints that answer 204 No Content.
async fn send_empty(req: Result<Request, gloo_net::Error>) -> Result<(), ApiError> {
    let resp = req.map_err(|_| ApiError::Network)?.send().await.map_err(|_| ApiError::Network)?;
    if !resp.ok() {
        return Err(error_from(resp).await);
    }
    Ok(())
}

fn authed(req: RequestBuilder, token: &str) -> RequestBuilder {
    req.header("Authorization", &format!("Bearer {token}"))
}

/// `invite` is the code from an /invite/ link, needed when the server is invite-only.
pub async fn signup(username: &str, password: &str, invite: Option<&str>) -> Result<Session, ApiError> {
    send(Request::post(&format!("{}/auth/signup", base()))
        .json(&serde_json::json!({ "username": username, "password": password, "invite": invite })))
    .await
}

pub async fn login(username: &str, password: &str) -> Result<Session, ApiError> {
    send(Request::post(&format!("{}/auth/login", base()))
        .json(&serde_json::json!({ "username": username, "password": password })))
    .await
}

pub async fn logout(token: &str) {
    let _ = authed(Request::post(&format!("{}/auth/logout", base())), token).send().await;
}

#[derive(Deserialize)]
struct Conversations {
    conversations: Vec<Conversation>,
}

pub async fn conversations(token: &str) -> Result<Vec<Conversation>, ApiError> {
    send::<Conversations>(authed(Request::get(&format!("{}/conversations?tasks=1", base())), token).build())
        .await
        .map(|c| c.conversations)
}

pub async fn open_dm(token: &str, username: &str) -> Result<Conversation, ApiError> {
    send(authed(Request::post(&format!("{}/dms", base())), token)
        .json(&serde_json::json!({ "username": username })))
    .await
}

#[derive(Deserialize)]
struct Users {
    users: Vec<User>,
}

pub async fn search_users(token: &str, q: &str) -> Result<Vec<User>, ApiError> {
    let url = format!("{}/users?q={}", base(), js_sys::encode_uri_component(q));
    send::<Users>(authed(Request::get(&url), token).build()).await.map(|u| u.users)
}

#[derive(Deserialize)]
struct Messages {
    messages: Vec<Message>,
}

/// Messages around `id` (for jumping to a search result). Ascending.
pub async fn messages_around(token: &str, conv: i64, id: i64) -> Result<Vec<Message>, ApiError> {
    let url = format!("{}/conversations/{conv}/messages?limit=50&around={id}", base());
    send::<Messages>(authed(Request::get(&url), token).build()).await.map(|m| m.messages)
}

pub async fn edit_message(token: &str, id: i64, body: &str) -> Result<Message, ApiError> {
    send(authed(Request::patch(&format!("{}/messages/{id}", base())), token).json(&serde_json::json!({ "body": body })))
        .await
}

pub async fn delete_message(token: &str, id: i64) -> Result<(), ApiError> {
    send_empty(authed(Request::delete(&format!("{}/messages/{id}", base())), token).build()).await
}

pub async fn delete_preview(token: &str, id: i64) -> Result<(), ApiError> {
    send_empty(authed(Request::delete(&format!("{}/messages/{id}/preview", base())), token).build()).await
}

pub async fn react(token: &str, id: i64, emoji: &str, on: bool) -> Result<Message, ApiError> {
    let url = format!("{}/messages/{id}/reactions/{}", base(), js_sys::encode_uri_component(emoji));
    let req = if on { Request::put(&url) } else { Request::delete(&url) };
    send(authed(req, token).build()).await
}

pub async fn mark_read(token: &str, conv: i64, message_id: i64) {
    if let Ok(r) = authed(Request::post(&format!("{}/conversations/{conv}/read", base())), token)
        .json(&serde_json::json!({ "message_id": message_id }))
    {
        let _ = r.send().await;
    }
}

pub async fn typing(token: &str, conv: i64) {
    let _ = authed(Request::post(&format!("{}/conversations/{conv}/typing", base())), token).send().await;
}

#[derive(Deserialize)]
struct Presence {
    online: Vec<i64>,
}

pub async fn presence(token: &str) -> Result<Vec<i64>, ApiError> {
    send::<Presence>(authed(Request::get(&format!("{}/presence", base())), token).build()).await.map(|p| p.online)
}

#[derive(Clone, Deserialize)]
pub struct CommandInfo {
    pub command: String,
    pub description: String,
    pub bot: User,
}

#[derive(Deserialize)]
struct Commands {
    commands: Vec<CommandInfo>,
}

/// Slash commands of the bots in a conversation.
pub async fn commands(token: &str, conv: i64) -> Result<Vec<CommandInfo>, ApiError> {
    send::<Commands>(authed(Request::get(&format!("{}/conversations/{conv}/commands", base())), token).build())
        .await
        .map(|c| c.commands)
}

/// Runs a slash command. The bot's reply arrives as a normal message event.
pub async fn run_command(token: &str, conv: i64, command: &str, text: &str) -> Result<(), ApiError> {
    send_raw(authed(Request::post(&format!("{}/conversations/{conv}/commands", base())), token)
        .json(&serde_json::json!({ "command": command, "text": text })))
        .await
        .map(|_| ())
}

pub async fn search(token: &str, q: &str) -> Result<Vec<Message>, ApiError> {
    let url = format!("{}/search?q={}", base(), js_sys::encode_uri_component(q));
    send::<Messages>(authed(Request::get(&url), token).build()).await.map(|m| m.messages)
}

/// Newest messages before `before`, or (with `after`) the ones after it. Always ascending.
pub async fn messages(token: &str, conv: i64, before: Option<i64>, after: Option<i64>) -> Result<Vec<Message>, ApiError> {
    let mut url = format!("{}/conversations/{conv}/messages?limit=50", base());
    if let Some(b) = before {
        url += &format!("&before={b}");
    }
    if let Some(a) = after {
        url += &format!("&after={a}");
    }
    send::<Messages>(authed(Request::get(&url), token).build()).await.map(|m| m.messages)
}

pub async fn send_message(
    token: &str,
    conv: i64,
    body: &str,
    client_id: &str,
    attachment_ids: &[i64],
    reply_to: Option<i64>,
) -> Result<Message, ApiError> {
    send(authed(Request::post(&format!("{}/conversations/{conv}/messages", base())), token).json(&serde_json::json!({
        "body": body, "client_id": client_id, "attachment_ids": attachment_ids, "reply_to_id": reply_to
    })))
    .await
}

/// Uploads a file with progress (0.0-1.0) reported as it goes. fetch() can't report
/// upload progress, so this uses XMLHttpRequest. Returns the request so it can be aborted.
pub fn upload(
    token: &str,
    conv: i64,
    file: &web_sys::File,
    on_progress: impl Fn(f64) + 'static,
    done: impl FnOnce(Result<Attachment, ApiError>) + 'static,
) -> Option<web_sys::XmlHttpRequest> {
    use wasm_bindgen::{closure::Closure, JsCast};
    let xhr = web_sys::XmlHttpRequest::new().ok()?;
    let url = format!("{}/conversations/{conv}/files?name={}", base(), js_sys::encode_uri_component(&file.name()));
    xhr.open("POST", &url).ok()?;
    xhr.set_request_header("Authorization", &format!("Bearer {token}")).ok()?;
    let progress = Closure::<dyn Fn(web_sys::ProgressEvent)>::new(move |e: web_sys::ProgressEvent| {
        if e.length_computable() && e.total() > 0.0 {
            on_progress(e.loaded() / e.total());
        }
    });
    if let Ok(up) = xhr.upload() {
        up.set_onprogress(Some(progress.as_ref().unchecked_ref()));
    }
    progress.forget();
    let x = xhr.clone();
    let finish = Closure::once(move || {
        let status = x.status().unwrap_or(0);
        let text = x.response_text().ok().flatten().unwrap_or_default();
        let result = if (200..300).contains(&status) {
            serde_json::from_str(&text).map_err(|_| ApiError::Network)
        } else if status == 0 {
            Err(ApiError::Network)
        } else {
            match serde_json::from_str::<ErrorBody>(&text) {
                Ok(e) if e.error.code == "unauthorized" => Err(ApiError::Unauthorized),
                Ok(e) => Err(ApiError::Server(e.error.message)),
                Err(_) => Err(ApiError::Network),
            }
        };
        done(result);
    });
    // loadend fires once for success, error and abort alike.
    xhr.set_onloadend(Some(finish.as_ref().unchecked_ref()));
    finish.forget();
    xhr.send_with_opt_blob(Some(file)).ok()?;
    Some(xhr)
}

pub async fn update_me(token: &str, display_name: &str) -> Result<User, ApiError> {
    send(authed(Request::patch(&format!("{}/me", base())), token)
        .json(&serde_json::json!({ "display_name": display_name })))
    .await
}

pub async fn set_avatar(token: &str, file: &web_sys::File) -> Result<User, ApiError> {
    send(authed(Request::put(&format!("{}/me/avatar", base())), token).body(wasm_bindgen::JsValue::from(file.clone())))
        .await
}

pub async fn clear_avatar(token: &str) -> Result<User, ApiError> {
    send(authed(Request::delete(&format!("{}/me/avatar", base())), token).build()).await
}

#[derive(Deserialize)]
struct Workspaces {
    workspaces: Vec<Workspace>,
}

pub async fn workspaces(token: &str) -> Result<Vec<Workspace>, ApiError> {
    send::<Workspaces>(authed(Request::get(&format!("{}/workspaces", base())), token).build())
        .await
        .map(|w| w.workspaces)
}

pub async fn create_workspace(token: &str, name: &str) -> Result<Workspace, ApiError> {
    send(authed(Request::post(&format!("{}/workspaces", base())), token).json(&serde_json::json!({ "name": name })))
        .await
}

#[derive(Deserialize)]
struct Members {
    members: Vec<Member>,
}

pub async fn members(token: &str, ws: i64) -> Result<Vec<Member>, ApiError> {
    send::<Members>(authed(Request::get(&format!("{}/workspaces/{ws}/members", base())), token).build())
        .await
        .map(|m| m.members)
}

pub async fn remove_member(token: &str, ws: i64, user: i64) -> Result<(), ApiError> {
    send_empty(authed(Request::delete(&format!("{}/workspaces/{ws}/members/{user}", base())), token).build()).await
}

pub async fn agents(token: &str, ws: i64) -> Result<Agents, ApiError> {
    send(authed(Request::get(&format!("{}/workspaces/{ws}/agents", base())), token).build()).await
}

/// Changes the agent `id`, or creates one.
pub async fn save_agent(token: &str, ws: i64, id: Option<i64>, body: &serde_json::Value) -> Result<Agent, ApiError> {
    let req = match id {
        Some(id) => Request::put(&format!("{}/agents/{id}", base())),
        None => Request::post(&format!("{}/workspaces/{ws}/agents", base())),
    };
    send(authed(req, token).json(body)).await
}

pub async fn openknow(token: &str, ws: i64) -> Result<OpenKnowSettings, ApiError> {
    send(authed(Request::get(&format!("{}/workspaces/{ws}/openknow", base())), token).build()).await
}

pub async fn save_openknow(token: &str, ws: i64, body: &serde_json::Value) -> Result<OpenKnowSettings, ApiError> {
    send(authed(Request::put(&format!("{}/workspaces/{ws}/openknow", base())), token).json(body)).await
}

pub async fn delete_openknow(token: &str, ws: i64) -> Result<(), ApiError> {
    send_empty(authed(Request::delete(&format!("{}/workspaces/{ws}/openknow", base())), token).build()).await
}

pub async fn agent_steps(token: &str, task: i64) -> Result<Steps, ApiError> {
    send(authed(Request::get(&format!("{}/agent-tasks/{task}/steps", base())), token).build()).await
}

pub async fn stop_agent(token: &str, task: i64) -> Result<(), ApiError> {
    send_empty(authed(Request::post(&format!("{}/agent-tasks/{task}/stop", base())), token).build()).await
}

pub async fn delete_agent(token: &str, id: i64) -> Result<(), ApiError> {
    send_empty(authed(Request::delete(&format!("{}/agents/{id}", base())), token).build()).await
}

pub async fn create_channel(token: &str, ws: i64, name: &str, private: bool) -> Result<Conversation, ApiError> {
    send(authed(Request::post(&format!("{}/workspaces/{ws}/channels", base())), token)
        .json(&serde_json::json!({ "name": name, "private": private })))
    .await
}

pub async fn add_channel_member(token: &str, conv: i64, username: &str) -> Result<Conversation, ApiError> {
    send(authed(Request::post(&format!("{}/conversations/{conv}/members", base())), token)
        .json(&serde_json::json!({ "username": username })))
    .await
}

pub async fn create_invite(token: &str, ws: i64, role: &str, channel_ids: &[i64]) -> Result<Invite, ApiError> {
    send(authed(Request::post(&format!("{}/workspaces/{ws}/invites", base())), token)
        .json(&serde_json::json!({ "role": role, "channel_ids": channel_ids })))
    .await
}

pub async fn get_invite(token: &str, code: &str) -> Result<Invite, ApiError> {
    let code = js_sys::encode_uri_component(code);
    send(authed(Request::get(&format!("{}/invites/{code}", base())), token).build()).await
}

pub async fn accept_invite(token: &str, code: &str) -> Result<Workspace, ApiError> {
    let code = js_sys::encode_uri_component(code);
    send(authed(Request::post(&format!("{}/invites/{code}/accept", base())), token).build()).await
}

// ---- projects and tasks ----

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Project {
    pub id: i64,
    pub workspace_id: i64,
    /// Starts its tasks' refs, like WEM-12.
    pub key: String,
    pub name: String,
    pub archived: bool,
    /// The bots and AI agents that can use it.
    pub bots: Vec<User>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Task {
    pub id: i64,
    pub project_id: i64,
    pub number: i64,
    #[serde(rename = "ref")]
    pub key: String,
    pub conversation_id: i64,
    pub title: String,
    pub body: String,
    pub status: String,
    pub priority: String,
    pub assignee: Option<User>,
    pub created_by: User,
    pub source: Option<TaskSource>,
    pub created_at: String,
    pub updated_at: String,
    pub closed_at: Option<String>,
}

/// The message a task was made from.
#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct TaskSource {
    pub conversation_id: i64,
    pub message_id: i64,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct TaskEvent {
    pub actor: User,
    /// Each changed field, with its old and new value.
    pub change: std::collections::BTreeMap<String, (Option<String>, Option<String>)>,
    pub created_at: String,
}

#[derive(Deserialize)]
pub struct TaskDetail {
    pub task: Task,
    pub history: Vec<TaskEvent>,
    pub conversation: Conversation,
}

#[derive(Deserialize)]
struct Projects {
    projects: Vec<Project>,
}

#[derive(Deserialize)]
struct Tasks {
    tasks: Vec<Task>,
}

pub async fn projects(token: &str) -> Result<Vec<Project>, ApiError> {
    send::<Projects>(authed(Request::get(&format!("{}/projects", base())), token).build()).await.map(|p| p.projects)
}

/// Changes the project `id`, or creates one in the workspace.
pub async fn save_project(token: &str, ws: i64, id: Option<i64>, body: &serde_json::Value) -> Result<Project, ApiError> {
    let req = match id {
        Some(id) => Request::patch(&format!("{}/projects/{id}", base())),
        None => Request::post(&format!("{}/workspaces/{ws}/projects", base())),
    };
    send(authed(req, token).json(body)).await
}

pub async fn tasks(token: &str, project: i64) -> Result<Vec<Task>, ApiError> {
    send::<Tasks>(authed(Request::get(&format!("{}/projects/{project}/tasks", base())), token).build()).await.map(|t| t.tasks)
}

pub async fn task(token: &str, project: i64, number: i64) -> Result<TaskDetail, ApiError> {
    send(authed(Request::get(&format!("{}/projects/{project}/tasks/{number}", base())), token).build()).await
}

/// Changes a task, or creates one in the project.
pub async fn save_task(token: &str, project: i64, number: Option<i64>, body: &serde_json::Value) -> Result<Task, ApiError> {
    let req = match number {
        Some(n) => Request::patch(&format!("{}/projects/{project}/tasks/{n}", base())),
        None => Request::post(&format!("{}/projects/{project}/tasks", base())),
    };
    send(authed(req, token).json(body)).await
}
