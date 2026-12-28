-- Uninstall MSNZap.app: removes the app and, only if asked, the user's data.
set choice to button returned of (display dialog "Remover o MSNZap deste Mac?" & return & return & "Remove MSNZap from this Mac?" with title "MSNZap" buttons {"Cancelar / Cancel", "Remover / Remove"} default button 1 cancel button 1 with icon caution)
set dataChoice to button returned of (display dialog "Apagar também as suas conversas salvas, a conexão com o WhatsApp e as configurações do Messenger? Isso não pode ser desfeito. Os arquivos recebidos e o histórico do próprio Messenger ficam em Documentos." & return & return & "Also delete your saved conversations, WhatsApp connection and Messenger settings? This cannot be undone. Received files and Messenger's own history stay in Documents." with title "MSNZap" buttons {"Apagar tudo / Delete all", "Manter / Keep"} default button 2 with icon caution)
-- The app saves and stops everything first. The last command is for a launcher that was killed.
do shell script "pkill -TERM -x MSNZapLauncher; i=0; while pgrep -U $(id -u) -x MSNZapLauncher >/dev/null && [ $i -lt 40 ]; do sleep 1; i=$((i+1)); done; WINEPREFIX=\"$HOME/Library/Application Support/MSNZap/wine\" /Applications/MSNZap.app/Contents/Resources/wine/bin/wineserver -k; true"
do shell script "rm -rf '/Applications/MSNZap.app' '/Applications/Utilities/Uninstall MSNZap.app'; pkgutil --forget com.msnzap.app; true" with administrator privileges
if dataChoice is "Apagar tudo / Delete all" then
	do shell script "rm -rf \"$HOME/Library/Application Support/MSNZap\""
end if
display dialog "O MSNZap foi removido. No celular, remova-o também em WhatsApp > Aparelhos conectados." & return & return & "MSNZap was removed. On your phone, remove it in WhatsApp > Linked devices as well." with title "MSNZap" buttons {"OK"} default button 1
