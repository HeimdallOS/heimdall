// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package hydrophone

import "github.com/siderolabs/talos/pkg/machinery/version"

type product struct {
	Vendor           string `yaml:"vendor"`
	Name             string `yaml:"name"`
	Version          string `yaml:"version"`
	WebsiteURL       string `yaml:"website_url"`
	RepoURL          string `yaml:"repo_url"`
	DocumentationURL string `yaml:"documentation_url"`
	ProductLogoURL   string `yaml:"product_logo_url"`
	Type             string `yaml:"type"`
	Description      string `yaml:"description"`
	ContactEmail     string `yaml:"contact_email_address"`
}

var talos = product{
	Vendor:           "The HeimdallOS Authors",
	Name:             "HeimdallOS",
	Version:          version.Tag,
	WebsiteURL:       "https://heimdallos.github.io/",
	RepoURL:          "https://github.com/HeimdallOS/heimdall",
	DocumentationURL: "https://heimdallos.github.io/docs/",
	ProductLogoURL:   "https://raw.githubusercontent.com/HeimdallOS/heimdall/main/brand/heimdallos-logo-dark.svg",
	Type:             "installer",
	Description:      "HeimdallOS is a community fork of Talos Linux: an immutable operating system that runs Kubernetes and is managed through an API.",
	ContactEmail:     "",
}
