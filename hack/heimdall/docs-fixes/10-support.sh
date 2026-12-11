#!/bin/bash
# The support bundle: unencrypted by default, then encrypted to an age key and an SSH key.
source ~/fixes/demo.sh
mkdir -p ~/support && cd ~/support
say "the default: an unencrypted bundle with a warning"
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4,10.5.0.5 support -O support.zip
run ls -lh support.zip
run unzip -l support.zip '|' tail -n 1
say "encrypted to the age key of the person who should read it"
run age-keygen -o maintainer.key
run 'talosctl -n 10.5.0.2,10.5.0.5 support --encrypt-to "$(age-keygen -y maintainer.key)" -O support.zip'
run ls -lh support.zip.age
run age --decrypt -i maintainer.key -o decrypted.zip support.zip.age
run unzip -l decrypted.zip '|' tail -n 1
say "encrypted to SSH keys listed in a file"
run ssh-keygen -q -t ed25519 -N "''" -C maintainer@example.com -f id_ed25519
run cp id_ed25519.pub keys.txt
run talosctl -n 10.5.0.5 support --encrypt-to keys.txt -O ssh.zip
run age --decrypt -i id_ed25519 -o ssh-decrypted.zip ssh.zip.age
run unzip -l ssh-decrypted.zip '|' tail -n 1
say "a value that is neither a key nor a file"
run talosctl -n 10.5.0.5 support --encrypt-to 3AA5C34371567BD2 -O bad.zip
