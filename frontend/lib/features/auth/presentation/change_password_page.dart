import 'package:flutter_form_builder/flutter_form_builder.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:form_builder_validators/form_builder_validators.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, showError;
import '../application/auth_controller.dart';

/// Shown (by the router) whenever the signed-in user still has a temporary password.
/// The server refuses farm data with `password_change_required` until this succeeds.
class ChangePasswordPage extends ConsumerStatefulWidget {
  const ChangePasswordPage({super.key});

  @override
  ConsumerState<ChangePasswordPage> createState() => _ChangePasswordPageState();
}

class _ChangePasswordPageState extends ConsumerState<ChangePasswordPage> {
  final _form = GlobalKey<FormBuilderState>();
  bool _busy = false;

  Future<void> _submit() async {
    if (!(_form.currentState?.saveAndValidate() ?? false)) return;
    final v = _form.currentState!.value;
    setState(() => _busy = true);
    try {
      await ref.read(authControllerProvider.notifier).changePassword(v['current'] as String, v['next'] as String);
    } on ApiException catch (e) {
      if (mounted) showError(context, e.message);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context).textTheme;
    return Scaffold(
      appBar: AppBar(
        title: Text(l.changePasswordTitle),
        actions: [
          TextButton(onPressed: () => ref.read(authControllerProvider.notifier).signOut(), child: Text(l.signOut)),
        ],
      ),
      body: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.all(Tokens.lg),
          child: ContentWidth(
            child: AutofillGroup(
              child: FormBuilder(
                key: _form,
                child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
                  Text(l.changePasswordBody, style: t.bodyLarge),
                  const SizedBox(height: Tokens.lg),
                  FormBuilderTextField(
                    name: 'current',
                    obscureText: true,
                    autofillHints: const [AutofillHints.password],
                    decoration: InputDecoration(labelText: l.currentPassword),
                    validator: FormBuilderValidators.required(),
                  ),
                  const SizedBox(height: Tokens.md),
                  FormBuilderTextField(
                    name: 'next',
                    obscureText: true,
                    autofillHints: const [AutofillHints.newPassword],
                    decoration: InputDecoration(labelText: l.newPassword),
                    validator: FormBuilderValidators.compose([
                      FormBuilderValidators.required(),
                      FormBuilderValidators.minLength(10, errorText: l.passwordTooShort),
                      FormBuilderValidators.maxLength(128),
                    ]),
                  ),
                  const SizedBox(height: Tokens.md),
                  FormBuilderTextField(
                    name: 'confirm',
                    obscureText: true,
                    autofillHints: const [AutofillHints.newPassword],
                    decoration: InputDecoration(labelText: l.confirmPassword),
                    validator: (v) => v != _form.currentState?.fields['next']?.value ? l.passwordsDoNotMatch : null,
                    onSubmitted: (_) => _submit(),
                  ),
                  const SizedBox(height: Tokens.lg),
                  FilledButton(
                    onPressed: _busy ? null : _submit,
                    child: _busy
                        ? const SizedBox.square(dimension: 22, child: CircularProgressIndicator(strokeWidth: 2.5))
                        : Text(l.savePassword),
                  ),
                ]),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
