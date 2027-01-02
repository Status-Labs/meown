package io.meown

import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.rememberNavController
import androidx.navigation.toRoute
import coil3.ImageLoader
import coil3.compose.setSingletonImageLoaderFactory
import coil3.network.ktor3.KtorNetworkFetcherFactory
import io.meown.state.AppStore
import io.meown.ui.BoardScreen
import io.meown.ui.ChatScreen
import io.meown.ui.HomeScreen
import io.meown.ui.MeownTheme
import io.meown.ui.SignInScreen
import io.meown.ui.tokens
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable

@Serializable
private object Home

@Serializable
private data class Chat(val id: Long)

/** A project's board. */
@Serializable
private data class Board(val id: Long)

@Composable
fun App() {
    setSingletonImageLoaderFactory { ctx ->
        ImageLoader.Builder(ctx).components { add(KtorNetworkFetcherFactory()) }.build()
    }
    val store: AppStore = viewModel { AppStore() }
    val state by store.state.collectAsStateWithLifecycle()

    // Back in front: catch up now rather than when the socket notices it was cut off.
    LifecycleResumeEffect(Unit) {
        store.resume()
        onPauseOrDispose {}
    }

    MeownTheme {
        if (state.session == null) {
            SignInScreen(store, state.server)
            return@MeownTheme
        }
        val nav = rememberNavController()
        val scope = rememberCoroutineScope()
        NavHost(
            nav,
            startDestination = Home,
            modifier = Modifier.fillMaxSize().background(tokens.background),
            enterTransition = { slideInHorizontally { it / 3 } + fadeIn() },
            exitTransition = { fadeOut() },
            popEnterTransition = { EnterTransition.None },
            popExitTransition = { slideOutHorizontally { it / 3 } + fadeOut() },
        ) {
            composable<Home>(exitTransition = { ExitTransition.None }) {
                HomeScreen(
                    store,
                    state,
                    open = { nav.navigate(Chat(it)) { launchSingleTop = true } },
                    openBoard = { nav.navigate(Board(it)) { launchSingleTop = true } },
                )
            }
            composable<Chat> { entry ->
                ChatScreen(store, state, entry.toRoute<Chat>().id) { nav.popBackStack() }
            }
            composable<Board> { entry ->
                BoardScreen(store, state, entry.toRoute<Board>().id, back = { nav.popBackStack() }) { t ->
                    // A task opens as its discussion; following it may need the server first.
                    scope.launch { store.openTask(t.project_id, t.number)?.let { nav.navigate(Chat(it.conversationId)) } }
                }
            }
        }
    }
}
