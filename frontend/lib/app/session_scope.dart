import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_riverpod/misc.dart' show Override;
import 'package:material_ui/material_ui.dart';

import '../features/auth/application/auth_controller.dart';

/// Gives every signed-in session its own provider container. When a session ends (sign out, account deleted,
/// session revoked) the container and everything it holds in memory (lists, details, Today, insights) is
/// thrown away and a fresh one starts at the sign-in page, so the next person on a shared phone never sees
/// the previous user's data. (Before this, lists kept the last user's rows until they were refreshed.)
class SessionScope extends StatefulWidget {
  const SessionScope({super.key, required this.child, this.overrides = const []});
  final Widget child;

  /// Applied to every container (tests).
  final List<Override> overrides;

  @override
  State<SessionScope> createState() => _SessionScopeState();
}

class _SessionScopeState extends State<SessionScope> {
  late ProviderContainer _container = _start();

  ProviderContainer _start() {
    final c = ProviderContainer(overrides: widget.overrides);
    c.listen<AuthState>(authControllerProvider, (prev, next) {
      if (prev is AuthSignedIn && next is! AuthSignedIn && mounted) _restart();
    });
    return c;
  }

  void _restart() {
    final old = _container;
    setState(() => _container = _start());
    // dispose after the old tree has been unmounted
    WidgetsBinding.instance.addPostFrameCallback((_) => old.dispose());
  }

  @override
  void dispose() {
    _container.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => UncontrolledProviderScope(
    container: _container,
    child: KeyedSubtree(key: ObjectKey(_container), child: widget.child),
  );
}
