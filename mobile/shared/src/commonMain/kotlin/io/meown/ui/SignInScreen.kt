package io.meown.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import io.meown.state.AppStore
import kotlinx.coroutines.launch

@Composable
fun SignInScreen(store: AppStore, savedServer: String) {
    val server = rememberTextFieldState(savedServer)
    val username = rememberTextFieldState()
    val password = rememberTextFieldState()
    var signup by rememberSaveable { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val canSubmit = !busy && server.text.isNotBlank() && username.text.isNotBlank() && password.text.isNotEmpty()

    fun submit() {
        if (!canSubmit) return
        busy = true
        error = null
        scope.launch {
            error = store.signIn(server.text.toString(), username.text.toString(), password.text.toString(), signup)
            busy = false
        }
    }

    Box(
        Modifier.fillMaxSize().background(tokens.background).safeDrawingPadding().imePadding(),
        // Near the top rather than centered, so the fields stay put when the keyboard opens.
        contentAlignment = Alignment.TopCenter,
    ) {
        Column(
            Modifier.widthIn(max = 420.dp).fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 24.dp, vertical = 48.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text("Meown", style = MaterialTheme.typography.headlineMedium)
            Text(
                if (signup) "Make an account on your Meown server." else "Sign in to your Meown server.",
                color = tokens.muted,
            )
            Spacer(Modifier.height(8.dp))
            Field(
                server, "Server",
                placeholder = "chat.example.com",
                keyboard = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Next, autoCorrectEnabled = false),
                modifier = Modifier.fillMaxWidth(),
            )
            Field(
                username, "Username",
                keyboard = KeyboardOptions(imeAction = ImeAction.Next, autoCorrectEnabled = false),
                modifier = Modifier.fillMaxWidth(),
            )
            Field(
                password, "Password",
                keyboard = KeyboardOptions(keyboardType = KeyboardType.Password, imeAction = ImeAction.Go),
                onAction = { submit() },
                secret = true,
                modifier = Modifier.fillMaxWidth(),
            )
            error?.let { Text(it, color = tokens.destructive) }
            Spacer(Modifier.height(4.dp))
            PrimaryButton(if (signup) "Create account" else "Sign in", ::submit, Modifier.fillMaxWidth(), enabled = canSubmit)
            if (busy) {
                CircularProgressIndicator(Modifier.size(20.dp).align(Alignment.CenterHorizontally), color = tokens.muted, strokeWidth = 2.dp)
            }
            TextButton(onClick = { signup = !signup; error = null }, modifier = Modifier.align(Alignment.CenterHorizontally)) {
                Text(if (signup) "I have an account" else "Make an account", color = tokens.muted)
            }
        }
    }
}
