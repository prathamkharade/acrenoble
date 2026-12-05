import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../core/utils/deferred.dart';
// Heavier / less-visited screens are deferred: separate download chunks on web.
import '../features/admin/presentation/admin_page.dart' deferred as admin;
import '../features/auth/application/auth_controller.dart';
import '../features/auth/presentation/change_password_page.dart' deferred as change_password;
import '../features/auth/presentation/sign_in_page.dart';
import '../features/farm/presentation/farm_map_page.dart' deferred as farm_map;
import '../features/farm/presentation/farms_page.dart' deferred as farms;
import '../features/farm/presentation/plot_grid_page.dart' deferred as plot_grid;
import '../features/home/home_page.dart';
import '../features/media/media_page.dart' deferred as media;
import '../features/notes/presentation/note_edit_page.dart' deferred as note_edit;
import '../features/notes/presentation/notes_page.dart' deferred as notes;
import '../features/settings/settings_page.dart' deferred as settings;
import '../shared/widgets/app_shell.dart';

/// Bottom-nav / rail destinations. Add a tab = add an entry here + a branch below.
const destinations = [
  (icon: Icons.home_outlined, selected: Icons.home, label: 'Home'),
  (icon: Icons.agriculture_outlined, selected: Icons.agriculture, label: 'Farm'),
  (icon: Icons.sticky_note_2_outlined, selected: Icons.sticky_note_2, label: 'Notes'),
  (icon: Icons.perm_media_outlined, selected: Icons.perm_media, label: 'Files'),
  (icon: Icons.settings_outlined, selected: Icons.settings, label: 'Settings'),
];

const _publicPaths = {'/sign-in'};
const _changePassword = '/change-password';

final routerProvider = Provider<GoRouter>((ref) {
  // Bridge Riverpod → Listenable so GoRouter re-runs redirect on auth changes.
  final refresh = ValueNotifier<int>(0);
  ref.listen(authControllerProvider, (_, _) => refresh.value++);
  ref.onDispose(refresh.dispose);

  return GoRouter(
    initialLocation: '/',
    refreshListenable: refresh,
    redirect: (context, state) {
      final auth = ref.read(authControllerProvider);
      final path = state.matchedLocation;
      final isPublic = _publicPaths.contains(path);
      if (auth is AuthUnknown) return path == '/splash' ? null : '/splash?from=${Uri.encodeComponent(state.uri.toString())}';
      if (auth is AuthSignedOut && !isPublic) {
        final from = path == '/splash' ? state.uri.queryParameters['from'] : state.uri.toString();
        return '/sign-in${from == null || from == '/' ? '' : '?from=${Uri.encodeComponent(from)}'}';
      }
      // Temporary password (issued by an admin or owner): nothing else until it is replaced.
      if (auth is AuthSignedIn && auth.user.mustChangePassword) return path == _changePassword ? null : _changePassword;
      if (auth is AuthSignedIn && path == _changePassword) return '/';
      if (auth is AuthSignedIn && (isPublic || path == '/splash')) {
        return state.uri.queryParameters['from'] ?? (auth.user.isPlatformAdmin ? '/admin' : '/');
      }
      // Platform staff have no farm: their home is the admin panel. Farmers never reach it.
      if (auth is AuthSignedIn && auth.user.isPlatformAdmin && path == '/') return '/admin';
      if (auth is AuthSignedIn && !auth.user.isPlatformAdmin && path.startsWith('/admin')) return '/';
      return null;
    },
    routes: [
      GoRoute(path: '/splash', builder: (_, _) => const Scaffold(body: Center(child: CircularProgressIndicator()))),
      GoRoute(path: '/sign-in', builder: (_, _) => const SignInPage()),
      GoRoute(
        path: _changePassword,
        builder: (_, _) => DeferredPage(change_password.loadLibrary, () => change_password.ChangePasswordPage()),
      ),
      GoRoute(path: '/admin', builder: (_, _) => DeferredPage(admin.loadLibrary, () => admin.AdminPage())),
      StatefulShellRoute.indexedStack(
        builder: (_, _, shell) => AppShell(shell: shell),
        branches: [
          StatefulShellBranch(routes: [GoRoute(path: '/', builder: (_, _) => const HomePage())]),
          StatefulShellBranch(routes: [
            GoRoute(
              path: '/farm',
              builder: (_, _) => DeferredPage(farms.loadLibrary, () => farms.FarmsPage()),
              routes: [
                GoRoute(
                  path: 'plot/:plotId',
                  builder: (_, s) => DeferredPage(plot_grid.loadLibrary,
                      () => plot_grid.PlotGridPage(plotId: s.pathParameters['plotId']!, title: s.uri.queryParameters['title'])),
                ),
                GoRoute(
                  path: ':id',
                  builder: (_, s) => DeferredPage(farm_map.loadLibrary, () => farm_map.FarmMapPage(farmId: s.pathParameters['id']!)),
                ),
              ],
            ),
          ]),
          StatefulShellBranch(routes: [
            GoRoute(
              path: '/notes',
              builder: (_, _) => DeferredPage(notes.loadLibrary, () => notes.NotesPage()),
              routes: [
                GoRoute(
                  path: ':id',
                  builder: (_, s) => DeferredPage(note_edit.loadLibrary, () => note_edit.NoteEditPage(id: s.pathParameters['id']!)),
                ),
              ],
            ),
          ]),
          StatefulShellBranch(routes: [
            GoRoute(path: '/files', builder: (_, _) => DeferredPage(media.loadLibrary, () => media.MediaPage())),
          ]),
          StatefulShellBranch(routes: [
            GoRoute(path: '/settings', builder: (_, _) => DeferredPage(settings.loadLibrary, () => settings.SettingsPage())),
          ]),
        ],
      ),
    ],
    errorBuilder: (_, s) => Scaffold(body: Center(child: Text('Page not found: ${s.uri.path}'))),
  );
});
