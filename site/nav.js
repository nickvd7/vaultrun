(function () {
  var nav = document.getElementById("site-nav");
  if (!nav) return;

  var toggle = nav.querySelector(".nav-toggle");
  var menu = document.getElementById("nav-menu");
  var backdrop = nav.querySelector(".nav-backdrop");
  var productDd = document.getElementById("nav-dd-product");
  var productBtn = productDd && productDd.querySelector(".nav-dd-btn");

  function setOpen(open) {
    nav.classList.toggle("nav-open", open);
    document.body.classList.toggle("nav-lock", open);
    if (toggle) {
      toggle.setAttribute("aria-expanded", open ? "true" : "false");
      toggle.setAttribute("aria-label", open ? "Close menu" : "Open menu");
      toggle.textContent = open ? "✕" : "☰";
    }
  }

  function closeMobile() {
    setOpen(false);
    if (productDd) {
      productDd.classList.remove("open");
      if (productBtn) productBtn.setAttribute("aria-expanded", "false");
    }
  }

  if (toggle) {
    toggle.addEventListener("click", function () {
      setOpen(!nav.classList.contains("nav-open"));
    });
  }
  if (backdrop) backdrop.addEventListener("click", closeMobile);

  if (menu) {
    menu.querySelectorAll("a").forEach(function (a) {
      a.addEventListener("click", closeMobile);
    });
  }

  if (productDd && productBtn) {
    productBtn.addEventListener("click", function (e) {
      e.stopPropagation();
      var o = productDd.classList.toggle("open");
      productBtn.setAttribute("aria-expanded", o ? "true" : "false");
    });
    document.addEventListener("click", function (e) {
      if (!productDd.contains(e.target)) {
        productDd.classList.remove("open");
        productBtn.setAttribute("aria-expanded", "false");
      }
    });
  }

  document.addEventListener("keydown", function (e) {
    if (e.key === "Escape") {
      if (productDd) {
        productDd.classList.remove("open");
        if (productBtn) productBtn.setAttribute("aria-expanded", "false");
      }
      if (nav.classList.contains("nav-open")) closeMobile();
    }
  });
})();