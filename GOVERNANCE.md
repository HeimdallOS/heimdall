# Governance

HeimdallOS exists because we do not want an operating system that many companies depend on to depend on the plans of one owner.
This document sets out the rules that keep HeimdallOS in the hands of its community: who owns what, how decisions are made, and why nobody, including the people who started the project, can close its code.

## What guarantees that the code stays open

Some protections come from the licenses and from copyright law, so no person or organization can remove them.

- **Released code cannot be taken back.** Every version of HeimdallOS is published under MPL-2.0 and Apache-2.0. Both licenses are irrevocable: anyone who has a copy of the code can use, change and redistribute it under these licenses forever, even if the project itself disappears.
- **Nobody owns all of the code.** HeimdallOS does not use a Contributor License Agreement and never asks contributors to assign their copyright. Every contributor keeps the copyright in their own work and licenses it to the project under the Developer Certificate of Origin. Moving the code to a proprietary or source-available license would therefore require the consent of every author, which no single company or maintainer can give on behalf of the others.
- **Anyone can fork.** If the project ever loses the trust of its users, they can take the code and continue without us. We consider this a feature and will never try to prevent it.

The project adds its own rules on top of these protections:

1. HeimdallOS will never require a Contributor License Agreement or a copyright assignment.
2. Code in HeimdallOS is licensed only under Apache-2.0 or MPL-2.0. The only license change the project accepts is a move from MPL-2.0 to Apache-2.0, as described in [LICENSING.md](LICENSING.md). The project will not adopt any other license, including source-available licenses such as the Business Source License, for any part of HeimdallOS.
3. Every feature of HeimdallOS is open source. The project does not keep features for paying customers and does not ship closed components. Companies are free to sell support, hosting and services around HeimdallOS, but not to close parts of the project itself.
4. The services that HeimdallOS uses by default, such as the discovery service and the Image Factory, are open source, and anyone can run their own instance.

These rules can be changed only by the process for governance changes below, and rules 1 and 2 can be changed only in the direction of more openness.

## Nobody owns the project

The GitHub organization, the repositories, the website, the container registry and any domain names belong to the project, not to a person or a company.

- Every maintainer is an owner of the GitHub organization, and the organization always has owners from at least two different employers.
- No owner may remove another owner, delete or transfer a repository, or change the license of a repository without a vote of the maintainers.
- The source code is mirrored outside GitHub, so that the loss of the GitHub organization does not mean the loss of the project.
- When the project joins a neutral foundation, such as the Cloud Native Computing Foundation, we transfer the name, the organization and the domains to it.

## Maintainers and organizations

Maintainers review and merge pull requests, run the community meeting, prepare releases, and vote on decisions.
[MAINTAINERS.md](MAINTAINERS.md) lists the current maintainers and describes how new ones are nominated.

Organizations are welcome to join HeimdallOS and to send their engineers as contributors and maintainers.
To keep any single company from controlling the project, maintainers who work for the same employer have at most one third of the votes between them, however many of them there are.
While the project has fewer than three employers among its maintainers, each employer's votes count equally.

A maintainer who has not taken part in the project for six months becomes an emeritus maintainer and can return by asking the other maintainers.

## How decisions are made

Most decisions are made by lazy consensus.
A proposal is posted in an issue, a pull request or GitHub Discussions, and it is accepted if no maintainer objects within one week.
The weekly community meeting ([calendar](https://calendar.google.com/calendar/embed?src=ee1c769bd33788220fc2f1295f3f837ca815ff6088c281b7c80b0e7b93be1d0c%40group.calendar.google.com&ctz=Asia%2FAlmaty)) discusses proposals, but it does not decide anything that has not also been posted in writing, so that people who could not attend have a say.

If a maintainer objects and the discussion does not resolve the objection, the maintainers vote:

- Ordinary decisions, such as technical design, need a simple majority of the votes cast.
- New maintainers and the removal of a maintainer need a two-thirds majority of all maintainers.
- Governance changes, changes to this document, and changes to the owners of the GitHub organization need a two-thirds majority of all maintainers and are announced at least two weeks before the vote.

All decisions and votes are recorded in public: in the issue or pull request where they were made, or in the notes of the community meeting.

## Code of conduct

Everyone who takes part in HeimdallOS follows the [code of conduct](CODE_OF_CONDUCT.md).
